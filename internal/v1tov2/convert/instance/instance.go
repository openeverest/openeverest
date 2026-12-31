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

// Package instance converts a v1 DatabaseCluster into the v2 Instance that
// adopts the Percona custom resource v1 rendered it into.
//
// The Instance is built from the live custom resource, not from the
// DatabaseCluster and v2's defaults: the custom resource is what runs, so
// every value copied from it is one the provider renders back unchanged when
// it adopts the cluster. What the provider can't render back is either
// dropped and reported, or refused when dropping it would change what runs.
//
// Backups and monitoring are converted elsewhere. The custom resource's
// crVersion needs no conversion: the providers keep the one the cluster runs
// until its owner approves the upgrade.
package instance

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	commonv1 "github.com/openeverest/openeverest/api/v2/common/v1"
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/inventory"
	"github.com/openeverest/openeverest/v2/internal/v1tov2/providers"
)

// Annotations on the Instances the conversion builds.
const (
	// AnnotationAdoptedFrom names the v1 DatabaseCluster the Instance
	// replaces, as databasecluster.everest.percona.com/<name>.
	AnnotationAdoptedFrom = "migration.openeverest.io/adopted-from"
	// AnnotationAdoptedFromUID is the UID of that DatabaseCluster.
	AnnotationAdoptedFromUID = "migration.openeverest.io/adopted-from-uid"
)

// Component names, shared by the three Percona providers.
const (
	componentEngine       = "engine"
	componentProxy        = "proxy"
	componentConfigServer = "configServer"
	componentBackupAgent  = "backupAgent"
)

// Input is a v1 database and what the conversion reads besides it.
type Input struct {
	// Database is the database from the inventory, with its DatabaseCluster
	// and its Percona custom resource.
	Database *inventory.Database
	// Provider is the Provider of the release that takes the engine over.
	Provider *oecorev1.Provider
	// LoadBalancerConfig is the v1 LoadBalancerConfig the DatabaseCluster
	// names in spec.proxy.expose.loadBalancerConfigName, if any. The
	// annotations come from the custom resource, where v1 rendered the
	// config's templates; the config only checks them.
	LoadBalancerConfig *unstructured.Unstructured
	// PodSchedulingPolicy is the v1 PodSchedulingPolicy the DatabaseCluster
	// names in spec.podSchedulingPolicyName, if any. Like the
	// LoadBalancerConfig, it only checks what the custom resource carries.
	PodSchedulingPolicy *unstructured.Unstructured
}

// Result is the Instance that adopts a database, and what else adopting it
// takes.
type Result struct {
	Instance *oecorev1.Instance `json:"instance"`
	// SecretCopies are the Secrets to copy, in the Instance's namespace,
	// before the Instance is created: the provider reads them under other
	// names than the cluster uses.
	SecretCopies []SecretCopy `json:"secretCopies,omitempty"`
	// Dropped are the v1 settings v2 won't keep.
	Dropped []Note `json:"dropped,omitempty"`
	// Changed are the values transformed in a way the user should know about.
	Changed []Note `json:"changed,omitempty"`
}

// SecretCopy is a Secret to copy, data and type, to the name the provider
// reads.
//
// The copy must never replace a different Secret: when Target exists with
// other data, adopting the cluster fails instead, before the Instance is
// created. Keeping the stale Secret is no better than overwriting it. For
// MongoDB's encryption key either one leaves the data unreadable, since it
// is encrypted with the key in Source.
type SecretCopy struct {
	Namespace string `json:"namespace"`
	// Source is the Secret the cluster uses.
	Source string `json:"source"`
	// Target is the Secret the provider reads.
	Target string `json:"target"`
	// Holds says what the Secret holds, e.g. the users' credentials.
	Holds string `json:"holds"`
}

// Note is a remark about a v1 setting.
type Note struct {
	// Object is the kind and namespace/name of the v1 object.
	Object string `json:"object"`
	// Field is a JSON path in Object, empty if the note isn't about one field.
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// Convert builds the Instance that adopts in.Database.
func Convert(in Input) (*Result, error) {
	c, err := newConverter(in)
	if err != nil {
		return nil, err
	}
	if err := c.convert(); err != nil {
		return nil, fmt.Errorf("convert DatabaseCluster %s: %w", in.Database.Key(), err)
	}
	return c.res, nil
}

// converter holds the state of one conversion.
type converter struct {
	db       *inventory.Database
	provider *oecorev1.Provider
	lbc      *unstructured.Unstructured
	psp      *unstructured.Unstructured
	// cr is the live Percona custom resource.
	cr    map[string]any
	crRef string
	dcRef string

	topology string
	bundle   oecorev1.VersionBundle
	spec     *oecorev1.InstanceSpec
	// The parameters of the Instance, its topology and its components,
	// encoded once every one is set.
	instanceParams map[string]any
	topologyParams map[string]any
	params         map[string]map[string]any
	// sources map each component field the conversion sets, as its JSON
	// path in the ComponentSpec, to the field of the custom resource it came
	// from.
	sources map[string]map[string]string
	// operatorAffinity are the components whose schedulingPolicy writes out
	// the anti-affinity the operator gives the pods by default, which no
	// PodSchedulingPolicy set.
	operatorAffinity map[string]bool
	// images are the images the cluster runs, by component.
	images []liveImage
	res    *Result
}

// liveImage is an image a component of the cluster runs.
type liveImage struct {
	component string
	// field is the JSON path of the image in the custom resource.
	field string
	image string
}

func newConverter(in Input) (*converter, error) {
	db := in.Database
	switch {
	case db == nil || db.Object == nil:
		return nil, errors.New("no DatabaseCluster to convert")
	case db.Percona == nil || db.Percona.Object == nil:
		return nil, fmt.Errorf("convert DatabaseCluster %s: it has no Percona custom resource", db.Key())
	case in.Provider == nil:
		return nil, fmt.Errorf("convert DatabaseCluster %s: no Provider to convert it for", db.Key())
	}
	gvk, ok := db.Engine.PerconaGVK()
	if !ok {
		return nil, fmt.Errorf("convert DatabaseCluster %s: engine %q has no v2 provider", db.Key(), db.Engine)
	}
	cr := db.Percona.Object
	if got := cr.GroupVersionKind(); got != gvk {
		return nil, fmt.Errorf("convert DatabaseCluster %s: its custom resource is a %s, not a %s", db.Key(), got, gvk)
	}
	return &converter{
		db:               db,
		provider:         in.Provider,
		lbc:              in.LoadBalancerConfig,
		psp:              in.PodSchedulingPolicy,
		cr:               cr.Object,
		crRef:            objectRef(gvk.Kind, db.Namespace, db.Name),
		dcRef:            objectRef(inventory.DatabaseClusterGVK().Kind, db.Namespace, db.Name),
		instanceParams:   make(map[string]any),
		topologyParams:   make(map[string]any),
		params:           make(map[string]map[string]any),
		sources:          make(map[string]map[string]string),
		operatorAffinity: make(map[string]bool),
		res:              &Result{},
	}, nil
}

func (c *converter) convert() error {
	if !providers.AdmitsInstanceName(c.db.Name) {
		return fmt.Errorf("an Instance name must be an RFC 1035 label of at most 63 characters, and %s isn't one: restore a backup of the database into one with such a name in v1 first", c.db.Name)
	}
	topology, err := c.topologyOf()
	if err != nil {
		return err
	}
	if _, ok := c.provider.Spec.Topologies[topology]; !ok {
		return fmt.Errorf("provider %s has no %s topology", c.provider.Name, topology)
	}
	c.topology = topology

	bundle, err := selectBundle(c.provider, c.db.EngineVersion)
	if err != nil {
		return err
	}
	c.bundle = bundle

	c.res.Instance = c.newInstance()
	c.spec = &c.res.Instance.Spec

	switch c.db.Engine {
	case inventory.EnginePXC:
		err = c.convertPXC()
	case inventory.EnginePSMDB:
		err = c.convertPSMDB()
	case inventory.EnginePostgreSQL:
		err = c.convertPostgreSQL()
	}
	if err != nil {
		return err
	}
	if err := c.checkResourceRules(); err != nil {
		return err
	}

	c.checkLoadBalancerConfig()
	c.checkPodSchedulingPolicy()
	if err := c.pinImages(); err != nil {
		return err
	}
	if err := c.encodeParameters(); err != nil {
		return err
	}
	if err := c.pruneUnsupportedFields(); err != nil {
		return err
	}
	sortNotes(c.res.Dropped)
	sortNotes(c.res.Changed)
	return nil
}

// topologyOf returns the topology the cluster has.
func (c *converter) topologyOf() (string, error) {
	switch c.db.Engine {
	case inventory.EnginePSMDB:
		if boolean(c.cr, "spec", "sharding", "enabled") {
			return topologySharded, nil
		}
		return topologyReplicaSet, nil
	case inventory.EnginePXC, inventory.EnginePostgreSQL:
		return topologyCluster, nil
	default:
		return "", fmt.Errorf("engine %q has no v2 provider", c.db.Engine)
	}
}

// newInstance returns the Instance without its components.
func (c *converter) newInstance() *oecorev1.Instance {
	return &oecorev1.Instance{
		TypeMeta: metav1.TypeMeta{
			APIVersion: oecorev1.GroupVersion.String(),
			Kind:       "Instance",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      c.db.Name,
			Namespace: c.db.Namespace,
			Annotations: map[string]string{
				AnnotationAdoptedFrom:    "databasecluster.everest.percona.com/" + c.db.Name,
				AnnotationAdoptedFromUID: string(c.db.Object.GetUID()),
			},
		},
		Spec: oecorev1.InstanceSpec{
			ProviderRef: commonv1.ObjectRef{Name: c.provider.Name},
			Version:     c.bundle.Name,
			Topology:    &oecorev1.TopologySpec{Type: c.topology},
			Components:  make(map[string]oecorev1.ComponentSpec),
		},
	}
}

// source records that field of component came from crField of the custom
// resource.
func (c *converter) source(component, field, crField string) {
	if c.sources[component] == nil {
		c.sources[component] = make(map[string]string)
	}
	c.sources[component][field] = crField
}

func (c *converter) droppedf(object, field, format string, args ...any) {
	c.res.Dropped = append(c.res.Dropped, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}

func (c *converter) changedf(object, field, format string, args ...any) {
	c.res.Changed = append(c.res.Changed, Note{Object: object, Field: field, Message: fmt.Sprintf(format, args...)})
}

// copySecret records that source must be copied to target, unless they are
// the same Secret.
func (c *converter) copySecret(source, target, holds string) {
	if source == target {
		return
	}
	c.res.SecretCopies = append(c.res.SecretCopies, SecretCopy{
		Namespace: c.db.Namespace,
		Source:    source,
		Target:    target,
		Holds:     holds,
	})
}

// objectRef is how a note names an object: kind namespace/name, or kind name
// for a cluster-scoped object.
func objectRef(kind, namespace, name string) string {
	if namespace == "" {
		return kind + " " + name
	}
	return kind + " " + namespace + "/" + name
}

func sortNotes(notes []Note) {
	slices.SortStableFunc(notes, func(a, b Note) int {
		return cmp.Or(cmp.Compare(a.Object, b.Object), cmp.Compare(a.Field, b.Field))
	})
}
