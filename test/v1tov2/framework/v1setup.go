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

package framework

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// v1InstallTimeout bounds each attempt at installing a v1 chart. Its
// post-install hook approves the InstallPlans and waits for OLM to install
// the operators, which a loaded runner takes minutes over.
const v1InstallTimeout = "20m"

// wait is the flag of Helm and kubectl that makes them wait for what they
// changed.
const wait = "--wait"

// helmInstallV1 runs helm upgrade --install for a v1 chart whose hook
// installs the operators of namespace, and retries it once. It is v1's
// setup, not the thing under test: OLM sometimes installs the CSVs without
// ever recording them on the Subscriptions, which it then reports as "exists
// and is not referenced by a subscription", and the hook waits for that
// forever. Before the retry it logs why the hook is slow and clears that
// state.
func helmInstallV1(ctx context.Context, c *Cluster, namespace string, args ...string) error {
	args = append(args, wait, "--timeout", v1InstallTimeout)
	_, err := c.Helm(ctx, args...)
	if err == nil {
		return nil
	}
	Logf("installing v1 in %s failed, retrying once: %v\n%s", namespace, err, HookDiagnostics(ctx, c, namespace))
	if clearErr := clearStuckOLM(ctx, c, namespace); clearErr != nil {
		return errors.Join(err, fmt.Errorf("clear OLM's state in %s: %w", namespace, clearErr))
	}
	if _, retryErr := c.Helm(ctx, args...); retryErr != nil {
		Logf("installing v1 in %s failed again:\n%s", namespace, HookDiagnostics(ctx, c, namespace))
		return fmt.Errorf("%w; retried: %w", err, retryErr)
	}
	return nil
}

// addNamespaceV1 runs everestctl namespaces add for namespace, and retries it
// once, for the reason helmInstallV1 does. everestctl has no timeout of its
// own and waits for the hook forever, so each attempt gets
// v1InstallTimeout. everestctl refuses a namespace it manages already, even
// with --take-ownership, so the retry starts from scratch: it deletes the
// namespace, and with it the OLM objects and the Helm release in it.
func addNamespaceV1(ctx context.Context, c *Cluster, everestctl, namespace string) error {
	timeout, err := time.ParseDuration(v1InstallTimeout)
	if err != nil {
		return err
	}
	add := func() error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		_, err := Run(ctx, everestctl, "namespaces", "add", namespace, "--kubeconfig", c.Kubeconfig, "--skip-wizard")
		return err
	}
	err = add()
	if err == nil {
		return nil
	}
	Logf("adding %s with everestctl failed, retrying once: %v\n%s", namespace, err, HookDiagnostics(ctx, c, namespace))
	databases, listErr := c.Kubectl(ctx, "-n", namespace, "get", "databaseclusters.everest.percona.com", "-o", "name")
	if listErr != nil {
		return errors.Join(err, fmt.Errorf("list the databases of %s: %w", namespace, listErr))
	}
	if strings.TrimSpace(databases) != "" {
		return errors.Join(err, fmt.Errorf("not deleting %s, which has databases", namespace))
	}
	Logf("deleting the namespace %s, to add it again", namespace)
	if _, delErr := c.Kubectl(ctx, "delete", "namespace", namespace, wait, "--timeout", "10m"); delErr != nil {
		return errors.Join(err, fmt.Errorf("delete the namespace %s: %w", namespace, delErr))
	}
	if retryErr := add(); retryErr != nil {
		Logf("adding %s with everestctl failed again:\n%s", namespace, HookDiagnostics(ctx, c, namespace))
		return fmt.Errorf("%w; retried: %w", err, retryErr)
	}
	return nil
}

// HookDiagnostics describes the Helm hook Jobs of namespace, with their pods'
// logs, the namespace's events and its Subscriptions.
func HookDiagnostics(ctx context.Context, c *Cluster, namespace string) string {
	var b strings.Builder
	dump := func(title string, args ...string) {
		out, err := c.Kubectl(ctx, append([]string{"-n", namespace}, args...)...)
		if err != nil {
			out += "\n" + err.Error()
		}
		fmt.Fprintf(&b, "--- %s in %s\n%s\n", title, namespace, out)
	}
	dump("jobs", "describe", "jobs")
	pods, _ := c.Kubectl(ctx, "-n", namespace, "get", "pods", "-l", "job-name",
		"-o", "jsonpath={.items[*].metadata.name}",
	)
	for pod := range strings.FieldsSeq(pods) {
		dump("logs of "+pod, "logs", pod, "--all-containers", "--tail", "100")
	}
	dump("subscriptions", "get", "subscriptions.operators.coreos.com",
		"-o", "custom-columns=NAME:.metadata.name,STATE:.status.state,"+
			"CURRENT:.status.currentCSV,INSTALLED:.status.installedCSV,PLAN:.status.installPlanRef.name")
	dump("installplans", "get", "installplans.operators.coreos.com")
	// Who last wrote each Subscription, and its conditions: OLM's
	// resolution fails when a Subscription lost track of its CSV.
	dump("subscriptions in full", "get", "subscriptions.operators.coreos.com", "-o", "yaml", "--show-managed-fields")
	dump("events", "get", "events", "--sort-by=.lastTimestamp")
	return b.String()
}

// clearStuckOLM deletes the Subscriptions, InstallPlans and CSVs of namespace
// when one of its Subscriptions hasn't recorded an installed CSV, so that the
// retried install creates the Subscriptions again and OLM installs the
// operators afresh. It does nothing in a namespace with databases, as on a
// reused cluster, whose operators it would take away.
func clearStuckOLM(ctx context.Context, c *Cluster, namespace string) error {
	installed, err := c.Kubectl(ctx, "-n", namespace, "get", "subscriptions.operators.coreos.com",
		"-o", `jsonpath={range .items[*]}{.metadata.name}={.status.installedCSV}{"\n"}{end}`,
	)
	if err != nil {
		return err
	}
	stuck := false
	for line := range strings.Lines(installed) {
		stuck = stuck || strings.HasSuffix(strings.TrimSpace(line), "=")
	}
	if !stuck {
		return nil
	}
	databases, err := c.Kubectl(ctx, "-n", namespace, "get", "databaseclusters.everest.percona.com", "-o", "name")
	if err != nil || strings.TrimSpace(databases) != "" {
		Logf("leaving OLM's state in %s alone: it has databases, or they can't be listed: %v", namespace, err)
		return nil
	}
	Logf("deleting the Subscriptions, InstallPlans and CSVs of %s, which OLM got stuck on", namespace)
	_, err = c.Kubectl(ctx, "-n", namespace, "delete", wait, "--timeout", "5m",
		"subscriptions.operators.coreos.com,installplans.operators.coreos.com,clusterserviceversions.operators.coreos.com",
		"--all",
	)
	return err
}
