// everest
// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package instance provides CLI business logic for instance management.
package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"
	utilnet "k8s.io/apimachinery/pkg/util/net"

	"github.com/openeverest/openeverest/v2/client"
	"github.com/openeverest/openeverest/v2/pkg/cli"
	authcli "github.com/openeverest/openeverest/v2/pkg/cli/auth"
	"github.com/openeverest/openeverest/v2/pkg/cli/clienterr"
	"github.com/openeverest/openeverest/v2/pkg/cli/wait"
	"github.com/openeverest/openeverest/v2/pkg/common"
	"github.com/openeverest/openeverest/v2/pkg/output"
)

// Spec keys and values that both the create and update paths spell out.
const (
	specKey       = "spec"
	componentsKey = "components"
	nullValue     = "null"
)

type Config struct {
	Pretty bool
	YAML   bool // -o yaml: machine-readable YAML instead of JSON when Pretty is false
}

type CreateOptions struct {
	Name          string
	Namespace     string
	Provider      string
	Preset        string // InstancePreset name in the target namespace; mutually exclusive with ClusterPreset
	ClusterPreset string // ClusterInstancePreset name; mutually exclusive with Preset
	Cluster       string
	Version       string
	Topology      string
	Context       string        // overrides the active context when set
	ValuesFile    string        // path to a YAML values file with spec-level overrides (optional)
	Set           []string      // dot-notation overrides e.g. "components.engine.replicas=3"; takes precedence over ValuesFile
	Wait          bool          // block until the instance is ready
	Timeout       time.Duration // bounds --wait; must be positive
	DryRun        string        // cli.DryRunClient prints the Instance without sending it, cli.DryRunServer sends it with dryRun=All
	StorageSize   string        // engine storage.size; wins over the preset, -f and --set
	CPU           string        // engine CPU request and limit; wins over the preset, -f and --set
	Memory        string        // engine memory request and limit; wins over the preset, -f and --set
}

type InstanceCreator struct {
	config Config
	l      *zap.SugaredLogger
}

func NewInstanceCreator(cfg Config, l *zap.SugaredLogger) *InstanceCreator {
	ic := &InstanceCreator{config: cfg, l: l.With("component", "instance-creator")}
	if cfg.Pretty {
		ic.l = zap.NewNop().Sugar()
	}
	return ic
}

func (ic *InstanceCreator) Run(ctx context.Context, opts CreateOptions, cfgPath string) error {
	usesPreset := opts.Preset != "" || opts.ClusterPreset != ""
	if opts.Provider == "" && !usesPreset {
		return fmt.Errorf("--provider is required when --preset or --clusterpreset is not given")
	}
	if usesPreset && opts.Topology != "" {
		return fmt.Errorf("--topology cannot be combined with --preset or --clusterpreset")
	}
	if err := cli.CheckDryRun(opts.DryRun); err != nil {
		return err
	}
	if cli.IsDryRun(opts.DryRun) && opts.Wait {
		return fmt.Errorf("--dry-run cannot be combined with --wait")
	}
	if err := validateSizingFlags(opts); err != nil {
		return err
	}

	c, err := authcli.NewAPIClient(authcli.Config{Pretty: ic.config.Pretty}, ic.l.Desugar().Sugar(), cfgPath, opts.Context)
	if err != nil {
		return err
	}

	var (
		presetSpecBase map[string]any
		annotations    map[string]string
	)

	var pr *presetResult
	if opts.ClusterPreset != "" {
		pr, err = ic.getClusterInstancePreset(ctx, c, opts.ClusterPreset, opts.Cluster)
		if err != nil {
			return err
		}
		annotations = map[string]string{common.ClusterInstancePresetAnnotation: opts.ClusterPreset}
	} else if opts.Preset != "" {
		pr, err = ic.getInstancePreset(ctx, c, opts.Preset, opts.Cluster, opts.Namespace)
		if err != nil {
			return err
		}
		annotations = map[string]string{common.InstancePresetAnnotation: opts.Preset}
	}

	if pr != nil {
		if err := applyPresetDefaults(&opts, pr); err != nil {
			return err
		}

		presetSpecBase = pr.specMap
	}

	provResp, err := c.GetProviderWithResponse(ctx, opts.Cluster, opts.Provider)
	if err != nil {
		return fmt.Errorf("failed to fetch provider %q: %w", opts.Provider, err)
	}

	if provResp.StatusCode() == http.StatusNotFound {
		return fmt.Errorf("provider %q not found in cluster %q", opts.Provider, opts.Cluster)
	}

	if provResp.StatusCode() != http.StatusOK || provResp.JSON200 == nil {
		return fmt.Errorf("unexpected response fetching provider %q: %s", opts.Provider, provResp.Status())
	}

	prov := provResp.JSON200

	// A preset that pins no version is copied as it is: the runtime resolves
	// the provider's default bundle and freezes it in status.version, and an
	// instances:create-from-preset user may only send an exact copy.
	resolvedVersion := opts.Version
	if resolvedVersion == "" && pr == nil {
		resolvedVersion = defaultVersion(prov)
	}

	// Merge order: preset < -f file < --set flags < sizing flags.
	specOverrides, err := buildSpecOverrides(opts.ValuesFile, opts.Set)
	if err != nil {
		return err
	}

	resolvedTopology := opts.Topology
	if resolvedTopology == "" {
		if t, ok := specOverrides["topology"].(map[string]any); ok {
			resolvedTopology, _ = t["type"].(string)
		}
	}
	if resolvedTopology == "" && prov.Spec.DefaultTopology != nil {
		resolvedTopology = *prov.Spec.DefaultTopology
	}
	if resolvedTopology == "" {
		resolvedTopology = firstTopology(prov)
	} else if err := validateTopology(resolvedTopology, prov); err != nil {
		return err
	}
	if sizing := sizingOverrides(opts); sizing != nil {
		if specOverrides == nil {
			specOverrides = make(map[string]any)
		}
		deepMerge(specOverrides, sizing)
	}
	// Checked before the preset merge, so this only validates names the user
	// actually supplied via -f/--set, covering both instead of --set alone.
	if names := patchedComponents(specOverrides); len(names) > 0 {
		if err := validateComponentNames(names, prov, resolvedTopology); err != nil {
			return err
		}
	}
	// With no preset named and no sizing given, the provider's default
	// preset sizes the instance: the server defaults no capacity.
	var appliedPreset string
	var dp *defaultPreset
	if pr == nil && !specifiesSizing(specOverrides) {
		dp, err = ic.getDefaultClusterInstancePreset(ctx, c, opts, prov, resolvedTopology)
		if err != nil {
			return err
		}
		annotations = map[string]string{common.ClusterInstancePresetAnnotation: dp.name}
		appliedPreset = dp.name
		if opts.Version == "" {
			resolvedVersion = dp.version
		}
		presetSpecBase = dp.specMap
	}
	if presetSpecBase != nil {
		if specOverrides != nil {
			deepMerge(presetSpecBase, specOverrides)
		}
		dropPresetVolume(presetSpecBase, specOverrides)
		specOverrides = presetSpecBase
	}
	if dp != nil {
		// Reported once merged, so the sizing it lists is the sizing sent.
		ic.reportDefaultPreset(dp, opts.Provider, resolvedTopology)
	}

	if pr == nil {
		if missing := missingComponents(prov, resolvedTopology, specOverrides); len(missing) > 0 {
			return ic.missingComponentsError(ctx, c, opts, resolvedTopology, missing, appliedPreset)
		}
	}

	payload := buildPayload(opts.Name, opts.Provider, resolvedVersion, resolvedTopology, specOverrides, annotations)
	if opts.DryRun == cli.DryRunClient {
		return ic.emitClientDryRun(payload, opts)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to serialize instance spec: %w", err)
	}

	var params *client.CreateInstanceParams
	if opts.DryRun == cli.DryRunServer {
		dryRun := client.CreateInstanceParamsDryRunAll
		params = &client.CreateInstanceParams{DryRun: &dryRun}
	}
	resp, err := c.CreateInstanceWithBodyWithResponse(
		ctx,
		opts.Cluster,
		opts.Namespace,
		params,
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		return fmt.Errorf("create instance request failed: %w", err)
	}

	warnings, _ := utilnet.ParseWarningHeaders(resp.HTTPResponse.Header.Values("Warning"))
	for _, w := range warnings {
		output.PrintWarn(w.Text, ic.l, ic.config.Pretty)
	}

	if resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusCreated {
		if resp.StatusCode() == http.StatusConflict {
			return fmt.Errorf("instance %q already exists in namespace %q", opts.Name, opts.Namespace)
		}
		if msg, ok := clienterr.Message(clienterr.FromAPIError(resp.JSON422), resp.JSONDefault); ok {
			return fmt.Errorf("server error: %s", msg)
		}
		return fmt.Errorf("unexpected response creating instance: %s", resp.Status())
	}

	// The API returns the accepted Instance as JSON201 (or JSON200).
	created := resp.JSON201
	if created == nil {
		created = resp.JSON200
	}

	if opts.DryRun == cli.DryRunServer {
		return ic.emitServerDryRun(created, opts)
	}
	ic.l.Infof("created instance %q in namespace %q", opts.Name, opts.Namespace)

	if !opts.Wait {
		return ic.emitCreated(created, opts)
	}
	return ic.waitForInstance(ctx, c, created, opts)
}

// emitClientDryRun prints the Instance create would send: as YAML under a
// header in pretty mode, as the request body in JSON mode.
func (ic *InstanceCreator) emitClientDryRun(payload map[string]any, opts CreateOptions) error {
	if !ic.config.Pretty {
		if err := cli.Encode(os.Stdout, payload, ic.config.YAML); err != nil {
			return fmt.Errorf("failed to encode instance: %w", err)
		}
		return nil
	}
	out, err := yaml.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to encode instance: %w", err)
	}
	_, _ = fmt.Fprint(os.Stdout, output.Info("Dry run for instance %q, nothing sent", opts.Name))
	_, _ = os.Stdout.Write(out)
	return nil
}

// emitServerDryRun reports a create the server accepted without persisting it:
// a line in pretty mode, or in JSON/YAML mode the Instance the server would
// have stored, as a manifest ready to commit to Git (see writeManifest).
func (ic *InstanceCreator) emitServerDryRun(created *client.Instance, opts CreateOptions) error {
	if ic.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("Dry run for instance %q accepted by the server, nothing created", opts.Name))
		return nil
	}
	if created == nil {
		return fmt.Errorf("the server accepted instance %q but returned an unreadable response body", opts.Name)
	}
	return writeManifest(os.Stdout, created, ic.config.YAML)
}

// emitCreated reports a non-waiting create: a success line in pretty mode, or
// the created instance in JSON/YAML mode (so `create -o json`/`-o yaml` is parseable).
func (ic *InstanceCreator) emitCreated(created *client.Instance, opts CreateOptions) error {
	if ic.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Success("Instance %q created in namespace %q", opts.Name, opts.Namespace))
		return nil
	}
	// A 200/201 with an unparseable body would otherwise emit empty stdout.
	if created == nil {
		return fmt.Errorf("instance %q was created but the server returned an unreadable response body", opts.Name)
	}
	return writeInstance(created, ic.config.YAML)
}

// waitForInstance blocks until the instance is ready or will not become
// ready by waiting. Pretty mode streams progress then the final status; JSON
// mode emits one final object.
func (ic *InstanceCreator) waitForInstance(
	ctx context.Context,
	c *client.ClientWithResponses,
	created *client.Instance,
	opts CreateOptions,
) error {
	// Keep the latest instance seen, for the final output.
	var latest *client.Instance
	basePoll := newInstancePoll(c, opts.Cluster, opts.Namespace, opts.Name)
	poll := func(ctx context.Context) (*client.Instance, error) {
		inst, err := basePoll(ctx)
		if err == nil {
			latest = inst
		}
		return inst, err
	}

	var onUpdate func(string)
	if ic.config.Pretty {
		_, _ = fmt.Fprint(os.Stdout, output.Info("Instance %q created; waiting for it to become ready...", opts.Name))
		onUpdate = func(msg string) {
			_, _ = fmt.Fprintf(os.Stdout, "  %s\n", msg)
		}
	}

	err := wait.Until(ctx, poll, instanceCondition, wait.Options{
		Timeout:  opts.Timeout,
		OnUpdate: onUpdate,
		OnRetry:  func(err error) { ic.l.Warnf("%v — retrying", err) },
	})
	final := latest
	if final == nil {
		final = created
	}
	if errors.Is(err, wait.ErrTimeout) {
		// The wait is over, the Instance's provisioning is not: say where
		// it stands.
		return timedOut(final, opts.Name, opts.Timeout)
	}
	if err != nil {
		return err
	}

	if ic.config.Pretty {
		var buf bytes.Buffer
		printInstanceStatus(&buf, final, opts.Namespace, time.Now())
		_, _ = fmt.Fprint(os.Stdout, buf.String())
		_, _ = fmt.Fprint(os.Stdout, output.Success("Instance %q is ready", opts.Name))
		return nil
	}
	return writeInstance(final, ic.config.YAML)
}

func writeInstance(inst *client.Instance, asYAML bool) error {
	if inst == nil {
		return nil
	}
	if err := cli.Encode(os.Stdout, inst, asYAML); err != nil {
		return fmt.Errorf("failed to encode instance: %w", err)
	}
	return nil
}

// applyPresetDefaults copies provider/version/topology from the preset into opts,
// validating that an explicit --provider matches the preset's provider.
func applyPresetDefaults(opts *CreateOptions, pr *presetResult) error {
	presetName := opts.Preset
	if presetName == "" {
		presetName = opts.ClusterPreset
	}

	if pr.provider != "" && opts.Provider != "" && pr.provider != opts.Provider {
		return fmt.Errorf("--provider %q does not match preset %q provider %q", opts.Provider, presetName, pr.provider)
	}
	if opts.Provider == "" {
		if pr.provider == "" {
			return fmt.Errorf("preset %q does not specify a provider; use --provider to set one", presetName)
		}
		opts.Provider = pr.provider
	}
	if opts.Version == "" {
		opts.Version = pr.version
	}
	if pr.topology != "" {
		opts.Topology = pr.topology
	}
	return nil
}

type presetResult struct {
	specMap  map[string]any
	provider string
	version  string
	topology string
}

// getInstancePreset fetches the namespace-scoped InstancePreset.
func (ic *InstanceCreator) getInstancePreset(ctx context.Context, c *client.ClientWithResponses, preset, cluster, namespace string) (*presetResult, error) {
	resp, err := c.GetInstancePresetWithResponse(ctx, cluster, namespace, preset)
	if err != nil {
		return nil, fmt.Errorf("failed to get instance preset %q: %w", preset, err)
	}
	if resp.StatusCode() == http.StatusNotFound {
		return nil, fmt.Errorf("instance preset %q not found in namespace %q of cluster %q", preset, namespace, cluster)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf("unexpected response getting instance preset %q: %s", preset, resp.Status())
	}

	spec := resp.JSON200.Spec
	pr := &presetResult{
		provider: spec.ProviderRef.Name,
	}
	if spec.Version != nil {
		pr.version = *spec.Version
	}
	if spec.Topology != nil && spec.Topology.Type != nil {
		pr.topology = *spec.Topology.Type
	}
	if pr.specMap, err = specToMap(spec); err != nil {
		return nil, err
	}
	return pr, nil
}

// getClusterInstancePreset fetches cluster-scope ClusterInstancePreset.
func (ic *InstanceCreator) getClusterInstancePreset(ctx context.Context, c *client.ClientWithResponses, preset, cluster string) (*presetResult, error) {
	resp, err := c.GetClusterInstancePresetWithResponse(
		ctx,
		cluster,
		preset,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get cluster instance preset %q: %w", preset, err)
	}
	if resp.StatusCode() == http.StatusNotFound {
		return nil, fmt.Errorf("cluster instance preset %q not found in cluster %q", preset, cluster)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, fmt.Errorf("unexpected response getting cluster instance preset %q: %s", preset, resp.Status())
	}

	return presetFromCluster(resp.JSON200)
}

// presetFromCluster reads what create bootstraps from out of a
// ClusterInstancePreset.
func presetFromCluster(preset *client.ClusterInstancePreset) (*presetResult, error) {
	spec := preset.Spec
	pr := &presetResult{
		provider: spec.ProviderRef.Name,
	}
	if spec.Version != nil {
		pr.version = *spec.Version
	}
	if spec.Topology != nil && spec.Topology.Type != nil {
		pr.topology = *spec.Topology.Type
	}
	var err error
	if pr.specMap, err = specToMap(spec); err != nil {
		return nil, err
	}
	return pr, nil
}

func defaultVersion(prov *client.Provider) string {
	if prov.Spec.DefaultVersion != nil && *prov.Spec.DefaultVersion != "" {
		return *prov.Spec.DefaultVersion
	}
	if prov.Spec.Versions == nil || len(*prov.Spec.Versions) == 0 {
		return ""
	}
	return (*prov.Spec.Versions)[0].Name
}

// missingComponents lists the components that topology requires and spec
// does not set. Nothing fills them in on the server, so the create would be
// rejected.
func missingComponents(prov *client.Provider, topology string, spec map[string]any) []string {
	if prov.Spec.Topologies == nil {
		return nil
	}
	t, ok := (*prov.Spec.Topologies)[topology]
	if !ok || t.Components == nil {
		return nil
	}
	set := make(map[string]struct{})
	for _, name := range patchedComponents(spec) {
		set[name] = struct{}{}
	}
	var missing []string
	for name, comp := range *t.Components {
		if _, ok := set[name]; !ok && (comp.Optional == nil || !*comp.Optional) {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return missing
}

// missingComponentsError names the --set paths and the presets for topology
// that would fill in the missing components. appliedPreset names the
// default preset create applied, if any: it is left out of the presets
// offered, since it did not set them.
func (ic *InstanceCreator) missingComponentsError(ctx context.Context, c *client.ClientWithResponses, opts CreateOptions, topology string, missing []string, appliedPreset string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "topology %q of provider %q requires component(s) %s",
		topology, opts.Provider, strings.Join(missing, ", "),
	)
	if appliedPreset != "" {
		fmt.Fprintf(&b, ", which the default preset %q does not set", appliedPreset)
	}
	b.WriteString("; set them with --set or -f, for example:")
	for _, name := range missing {
		fmt.Fprintf(&b, "\n  --set components.%s.<field>=<value>", name)
	}
	var presets []string
	for _, p := range ic.presetFlags(ctx, c, opts, topology) {
		if appliedPreset == "" || p != "--clusterpreset "+appliedPreset {
			presets = append(presets, p)
		}
	}
	if len(presets) > 0 {
		if appliedPreset != "" {
			b.WriteString("\nor start from another preset:")
		} else {
			b.WriteString("\nor start from a preset:")
		}
		for _, p := range presets {
			b.WriteString("\n  " + p)
		}
	}
	return errors.New(b.String())
}

// presetFlags returns the --clusterpreset and --preset flags for the presets
// of opts.Provider with topology. Listing is only a hint, so a failed lookup
// leaves presets out instead of hiding the error it explains.
func (ic *InstanceCreator) presetFlags(ctx context.Context, c *client.ClientWithResponses, opts CreateOptions, topology string) []string {
	return append(clusterPresetFlags(ctx, c, opts, topology), namespacePresetFlags(ctx, c, opts, topology)...)
}

func clusterPresetFlags(ctx context.Context, c *client.ClientWithResponses, opts CreateOptions, topology string) []string {
	resp, err := c.ListClusterInstancePresetsWithResponse(ctx, opts.Cluster, &client.ListClusterInstancePresetsParams{Provider: &opts.Provider})
	if err != nil || resp.JSON200 == nil || resp.JSON200.Items == nil {
		return nil
	}
	var flags []string
	for _, p := range *resp.JSON200.Items {
		if p.Metadata != nil && p.Spec.Topology != nil && p.Spec.Topology.Type != nil && *p.Spec.Topology.Type == topology {
			flags = append(flags, "--clusterpreset "+p.Metadata.Name)
		}
	}
	return flags
}

func namespacePresetFlags(ctx context.Context, c *client.ClientWithResponses, opts CreateOptions, topology string) []string {
	resp, err := c.ListInstancePresetsWithResponse(ctx, opts.Cluster, opts.Namespace, &client.ListInstancePresetsParams{Provider: &opts.Provider})
	if err != nil || resp.JSON200 == nil || resp.JSON200.Items == nil {
		return nil
	}
	var flags []string
	for _, p := range *resp.JSON200.Items {
		if p.Metadata != nil && p.Spec.Topology != nil && p.Spec.Topology.Type != nil && *p.Spec.Topology.Type == topology {
			flags = append(flags, "--preset "+p.Metadata.Name)
		}
	}
	return flags
}

func firstTopology(prov *client.Provider) string {
	if prov.Spec.Topologies == nil {
		return ""
	}

	keys := make([]string, 0, len(*prov.Spec.Topologies))
	for k := range *prov.Spec.Topologies {
		keys = append(keys, k)
	}

	if len(keys) == 0 {
		return ""
	}

	sort.Strings(keys)
	return keys[0]
}

func validateTopology(topology string, prov *client.Provider) error {
	if prov.Spec.Topologies == nil {
		return nil
	}
	if _, ok := (*prov.Spec.Topologies)[topology]; !ok {
		names := make([]string, 0, len(*prov.Spec.Topologies))
		for k := range *prov.Spec.Topologies {
			names = append(names, k)
		}
		sort.Strings(names)
		return fmt.Errorf(
			"topology %q is not available for provider %q\nvalid topologies: %s",
			topology, providerName(prov), strings.Join(names, ", "),
		)
	}
	return nil
}

// validateComponentNames rejects component names the provider does not offer under
// the given topology.
func validateComponentNames(names []string, prov *client.Provider, topology string) error {
	// Topology components are the ground truth, but the API strips null entries,
	// so fall back to spec.components (global registry) when the topology map is empty.
	valid := map[string]struct{}{}
	if prov.Spec.Topologies != nil {
		if t, ok := (*prov.Spec.Topologies)[topology]; ok && t.Components != nil {
			for name := range *t.Components {
				valid[name] = struct{}{}
			}
		}
	}
	if len(valid) == 0 && prov.Spec.Components != nil {
		for name := range *prov.Spec.Components {
			valid[name] = struct{}{}
		}
	}
	if len(valid) == 0 {
		return nil // can't determine valid names; let the server validate
	}

	var invalid []string
	seen := map[string]struct{}{}
	for _, name := range names {
		if _, done := seen[name]; done {
			continue
		}
		seen[name] = struct{}{}
		if _, ok := valid[name]; !ok {
			invalid = append(invalid, name)
		}
	}

	if len(invalid) == 0 {
		return nil
	}

	validNames := make([]string, 0, len(valid))
	for name := range valid {
		validNames = append(validNames, name)
	}
	sort.Strings(validNames)
	sort.Strings(invalid)

	return fmt.Errorf(
		"invalid component(s) for provider %q with topology %q: %s\nvalid components: %s",
		providerName(prov),
		topology,
		strings.Join(invalid, ", "),
		strings.Join(validNames, ", "),
	)
}

func providerName(prov *client.Provider) string {
	if prov.Metadata == nil || prov.Metadata.Name == "" {
		return "<unknown>"
	}
	return prov.Metadata.Name
}

// buildSpecOverrides merges -f file values and --set overrides; --set wins.
func buildSpecOverrides(valuesFile string, setFlags []string) (map[string]any, error) {
	var base map[string]any

	if valuesFile != "" {
		loaded, err := loadValuesFile(valuesFile)
		if err != nil {
			return nil, err
		}
		base = loaded
	}

	overrides, err := parseSetFlags(setFlags)
	if err != nil {
		return nil, err
	}

	if base == nil {
		return overrides, nil
	}
	if overrides == nil {
		return base, nil
	}

	deepMerge(base, overrides)
	return base, nil
}

func loadValuesFile(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read values file %q: %w", path, err)
	}

	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("cannot parse values file %q: %w", path, err)
	}

	return raw, nil
}

// deepMerge merges src into dst; src scalars overwrite dst, maps recurse.
func deepMerge(dst, src map[string]any) {
	for k, sv := range src {
		dv, exists := dst[k]
		if !exists {
			dst[k] = sv
			continue
		}
		srcMap, srcIsMap := sv.(map[string]any)
		dstMap, dstIsMap := dv.(map[string]any)
		if srcIsMap && dstIsMap {
			deepMerge(dstMap, srcMap)
		} else {
			dst[k] = sv
		}
	}
}

// parseSetFlags parses "field.sub=value" entries into a nested map.
func parseSetFlags(setFlags []string) (map[string]any, error) {
	if len(setFlags) == 0 {
		return nil, nil
	}

	result := map[string]any{}

	for _, s := range setFlags {
		eqIdx := strings.Index(s, "=")
		if eqIdx < 0 {
			return nil, fmt.Errorf("invalid --set value %q: must be in the form field.subfield=value", s)
		}

		path := s[:eqIdx]
		rawValue := s[eqIdx+1:]

		if path == "" {
			return nil, fmt.Errorf("invalid --set flag %q: path must not be empty", s)
		}
		if strings.ContainsRune(path, '[') {
			return nil, fmt.Errorf("invalid --set flag %q: --set does not support list indices; set the whole list with -f", s)
		}

		segments := strings.Split(path, ".")
		value := coerceValue(rawValue)
		if err := deepSet(result, segments, value); err != nil {
			return nil, fmt.Errorf("conflicting --set paths at %q: %w", path, err)
		}
	}

	return result, nil
}

func coerceValue(s string) any {
	// A values file already yields nil for a YAML null; --set has to spell it out.
	if s == nullValue {
		return nil
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	return s
}

func deepSet(m map[string]any, path []string, value any) error {
	if len(path) == 1 {
		m[path[0]] = value
		return nil
	}

	child, ok := m[path[0]]
	if !ok {
		child = map[string]any{}
		m[path[0]] = child
	}

	childMap, ok := child.(map[string]any)
	if !ok {
		return fmt.Errorf("cannot set sub-field of scalar value at %q", path[0])
	}

	return deepSet(childMap, path[1:], value)
}

// buildPayload builds the Instance JSON payload; explicit flags win over --set/-f.
func buildPayload(name, provider, version, topology string, specOverrides map[string]any, annotations map[string]string) map[string]any {
	if specOverrides == nil {
		specOverrides = map[string]any{}
	}

	specOverrides["providerRef"] = map[string]any{"name": provider}
	if version != "" {
		specOverrides["version"] = version
	}
	if topology != "" {
		// Merge type into existing topology object to preserve topology.config from preset.
		if existing, ok := specOverrides["topology"].(map[string]any); ok {
			existing["type"] = topology
		} else {
			specOverrides["topology"] = map[string]any{"type": topology}
		}
	}

	metadata := map[string]any{"name": name}
	if len(annotations) > 0 {
		metadata["annotations"] = annotations
	}

	return map[string]any{
		"metadata": metadata,
		specKey:    specOverrides,
	}
}
