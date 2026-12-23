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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Snapshot is what the upgrade must keep of each database, at a point in
// time.
type Snapshot struct {
	Taken     time.Time                    `json:"taken"`
	Databases map[string]*DatabaseSnapshot `json:"databases"`
}

// DatabaseSnapshot is what the upgrade must keep of a database.
type DatabaseSnapshot struct {
	// Engine is the database's engine.
	Engine Engine `json:"engine"`
	// Upstream is the Percona custom resource.
	Upstream ObjectID `json:"upstream"`
	// CRVersion is the custom resource's spec.crVersion.
	CRVersion string `json:"crVersion"`
	// PVCs are the database's PersistentVolumeClaims, by name.
	PVCs map[string]ObjectID `json:"pvcs"`
	// Pods are the pods of the database's StatefulSets and Deployments, by
	// name, leaving out those of Jobs such as backups.
	Pods map[string]PodID `json:"pods"`
	// Services are the database's Services, by name.
	Services map[string]ServiceID `json:"services"`
	// Credentials are the SHA-256 of each key of the users Secret.
	Credentials map[string]string `json:"credentials"`
	// Rows are rows read through the client endpoint, by id.
	Rows map[int]string `json:"rows"`
}

// ObjectID is the identity of an object.
type ObjectID struct {
	UID types.UID `json:"uid"`
}

// PodID is the identity of a pod, and how often its containers, init
// containers (native sidecars) included, restarted.
type PodID struct {
	UID      types.UID `json:"uid"`
	Restarts int32     `json:"restarts"`
	// LastTermination says why and when a container of the pod last
	// terminated, e.g. "mongos: OOMKilled at 2026-12-21T01:20:00Z".
	LastTermination string `json:"lastTermination,omitempty"`
	// LastContainer is the container that last terminated, and LastLog
	// the end of the log of its run that did.
	LastContainer string `json:"lastContainer,omitempty"`
	LastLog       string `json:"lastLog,omitempty"`
}

// ServiceID is the identity of a Service, and what its clients depend on:
// its type, addresses, ports and the annotations that configure its load
// balancer.
type ServiceID struct {
	UID                      types.UID         `json:"uid"`
	Type                     string            `json:"type"`
	ClusterIP                string            `json:"address"`
	Ports                    []string          `json:"ports"`
	Annotations              map[string]string `json:"annotations,omitempty"`
	LoadBalancerSourceRanges []string          `json:"loadBalancerSourceRanges,omitempty"`
	ExternalTrafficPolicy    string            `json:"externalTrafficPolicy,omitempty"`
	Ingress                  []string          `json:"ingress,omitempty"`
}

func serviceID(s *corev1.Service) ServiceID {
	id := ServiceID{
		UID:                      s.UID,
		Type:                     string(s.Spec.Type),
		ClusterIP:                s.Spec.ClusterIP,
		LoadBalancerSourceRanges: s.Spec.LoadBalancerSourceRanges,
		ExternalTrafficPolicy:    string(s.Spec.ExternalTrafficPolicy),
		Annotations:              filterAnnotations(s.Annotations),
	}
	for _, p := range s.Spec.Ports {
		id.Ports = append(id.Ports, fmt.Sprintf("%s %s/%d->%s nodePort %d", p.Name, p.Protocol, p.Port, p.TargetPort.String(), p.NodePort))
	}
	for _, in := range s.Status.LoadBalancer.Ingress {
		id.Ingress = append(id.Ingress, in.IP+in.Hostname)
	}
	return id
}

func podID(p *corev1.Pod) PodID {
	id := PodID{UID: p.UID}
	var last time.Time
	for _, cs := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
		id.Restarts += cs.RestartCount
		if term := cs.LastTerminationState.Terminated; term != nil && term.FinishedAt.After(last) {
			last = term.FinishedAt.Time
			id.LastContainer = cs.Name
			id.LastTermination = fmt.Sprintf("%s: %s (exit %d) at %s",
				cs.Name, term.Reason, term.ExitCode, term.FinishedAt.UTC().Format(time.RFC3339),
			)
		}
	}
	return id
}

// lastLogLines is how much of a container's last log a snapshot keeps.
const lastLogLines = 20

// lastLog returns the end of the log of the run of container of pod that
// last terminated, or why it can't.
func lastLog(ctx context.Context, c *Cluster, namespace, pod, container string) string {
	out, err := c.Kubectl(ctx, "-n", namespace, "logs", pod, "-c", container, "--previous", "--tail", strconv.Itoa(lastLogLines))
	if err != nil {
		return fmt.Sprintf("no log: %v", err)
	}
	return strings.TrimSpace(out)
}

// Rows is the rows a scenario writes and expects back, by id.
type Rows map[int]string

// TakeSnapshot records the databases, and reads rows back through each
// one's client endpoint.
func TakeSnapshot(ctx context.Context, c *Cluster, dbs []*Database, rows Rows) (*Snapshot, error) {
	s := &Snapshot{Taken: time.Now().UTC(), Databases: make(map[string]*DatabaseSnapshot)}
	w := &Workload{Cluster: c}
	for _, d := range dbs {
		ds, err := snapshotDatabase(ctx, c.Client, d)
		if err != nil {
			return nil, err
		}
		for name, p := range ds.Pods {
			if p.LastContainer != "" {
				p.LastLog = lastLog(ctx, c, d.Namespace, name, p.LastContainer)
				ds.Pods[name] = p
			}
		}
		creds, err := w.Credentials(ctx, d)
		if err != nil {
			return nil, err
		}
		for k, v := range creds {
			sum := sha256.Sum256(v)
			ds.Credentials[k] = hex.EncodeToString(sum[:])
		}
		for id := range rows {
			// A probe that times out on a loaded node takes a proxy out of
			// its Service for a moment: retry rather than report it.
			if err := Eventually(ctx, 2*time.Minute, 5*time.Second, fmt.Sprintf("read row %d of %s", id, d.Key()), func() error {
				v, err := w.Read(ctx, d, id)
				ds.Rows[id] = v
				return err
			}); err != nil {
				return nil, err
			}
		}
		s.Databases[d.Key()] = ds
	}
	return s, nil
}

func snapshotDatabase(ctx context.Context, c client.Client, d *Database) (*DatabaseSnapshot, error) {
	up, err := Get(ctx, c, d.UpstreamGVK(), d.Namespace, d.Name)
	if err != nil {
		return nil, err
	}
	ds := &DatabaseSnapshot{
		Engine:      d.Engine,
		Upstream:    ObjectID{UID: up.GetUID()},
		PVCs:        make(map[string]ObjectID),
		Pods:        make(map[string]PodID),
		Services:    make(map[string]ServiceID),
		Credentials: make(map[string]string),
		Rows:        make(map[int]string),
	}
	ds.CRVersion, _, _ = unstructured.NestedString(up.Object, "spec", "crVersion")
	sel := client.MatchingLabels{"app.kubernetes.io/instance": d.Name}
	if d.Engine == PostgreSQL {
		sel = client.MatchingLabels{"postgres-operator.crunchydata.com/cluster": d.Name}
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := c.List(ctx, &pvcs, client.InNamespace(d.Namespace), sel); err != nil {
		return nil, fmt.Errorf("list the PVCs of %s: %w", d.Key(), err)
	}
	for _, p := range pvcs.Items {
		ds.PVCs[p.Name] = ObjectID{UID: p.UID}
	}
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(d.Namespace), sel); err != nil {
		return nil, fmt.Errorf("list the pods of %s: %w", d.Key(), err)
	}
	for _, p := range pods.Items {
		if !ownedByWorkload(&p) {
			continue
		}
		ds.Pods[p.Name] = podID(&p)
	}
	var svcs corev1.ServiceList
	if err := c.List(ctx, &svcs, client.InNamespace(d.Namespace), sel); err != nil {
		return nil, fmt.Errorf("list the Services of %s: %w", d.Key(), err)
	}
	for _, s := range svcs.Items {
		ds.Services[s.Name] = serviceID(&s)
	}
	if len(ds.Pods) == 0 || len(ds.PVCs) == 0 {
		return nil, fmt.Errorf("%s has %d pods and %d PVCs", d.Key(), len(ds.Pods), len(ds.PVCs))
	}
	return ds, nil
}

// ownedByWorkload reports whether a pod belongs to a StatefulSet or a
// Deployment, rather than to a Job.
func ownedByWorkload(p *corev1.Pod) bool {
	for _, o := range p.OwnerReferences {
		if o.Kind == "StatefulSet" || o.Kind == "ReplicaSet" {
			return true
		}
	}
	return false
}

// Write writes the snapshot to path, as JSON, for the artifacts of a run.
func (s *Snapshot) Write(path string) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the snapshot: %w", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return fmt.Errorf("write the snapshot: %w", err)
	}
	return nil
}
