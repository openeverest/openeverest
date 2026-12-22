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
	"os"
	"path/filepath"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// savePodsTimeout bounds a save of a database's pods.
const savePodsTimeout = 2 * time.Minute

// SavePods saves to dir what the pods of d are doing: their
// description, with their containers' last state and the probes that
// failed, the logs of every container's current and previous runs, and
// the namespace's events. It does nothing when dir is empty, and logs what
// it couldn't save rather than failing: it is for diagnosis alone.
func SavePods(ctx context.Context, c *Cluster, d *Database, dir string) {
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, savePodsTimeout)
	defer cancel()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		Logf("save the pods of %s: %v", d.Key(), err)
		return
	}
	save := func(name string, args ...string) {
		out, err := c.Kubectl(ctx, append([]string{"-n", d.Namespace}, args...)...)
		if err != nil {
			out += "\n" + err.Error()
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(out), 0o600); err != nil {
			Logf("save the pods of %s: %v", d.Key(), err)
		}
	}
	var pods corev1.PodList
	if err := c.Client.List(ctx, &pods, client.InNamespace(d.Namespace)); err != nil {
		Logf("save the pods of %s: list pods: %v", d.Key(), err)
	}
	var names []string
	for _, p := range pods.Items {
		if !strings.HasPrefix(p.Name, d.Name+"-") {
			continue
		}
		names = append(names, p.Name)
		for _, cs := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			save(p.Name+"-"+cs.Name+".txt", "logs", p.Name, "-c", cs.Name, "--timestamps")
			if cs.RestartCount > 0 {
				save(p.Name+"-"+cs.Name+"-previous.txt", "logs", p.Name, "-c", cs.Name, "--timestamps", "--previous")
			}
		}
	}
	if len(names) > 0 {
		save("describe.txt", append([]string{"describe", "pod"}, names...)...)
	}
	save("events.txt", "get", "events", "--sort-by=.lastTimestamp")
	Logf("saved the pods of %s to %s", d.Key(), dir)
}
