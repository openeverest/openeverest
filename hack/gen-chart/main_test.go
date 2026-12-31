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

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const crd = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  annotations:
    openeverest.io/contract-version: 2.0.0
  name: widgets.example.openeverest.io
spec:
  names:
    shortNames:
    - wd
`

const labelledCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  annotations:
    openeverest.io/contract-version: 2.0.0
    helm.sh/resource-policy: keep
  name: widgets.example.openeverest.io
  labels:
    openeverest.io/crd: "true"
    openeverest.io/version: 2.1.0
spec:
  names:
    shortNames:
      - wd
`

func TestSetMetadata(t *testing.T) {
	t.Parallel()
	labels := map[string]string{crdLabel: "true", versionLabel: "2.1.0"}
	annotations := map[string]string{resourcePolicyAnnotation: keepPolicy}
	out, err := setMetadata([]byte(crd), labels, annotations)
	require.NoError(t, err)
	assert.Equal(t, labelledCRD, string(out))

	again, err := setMetadata(out, labels, annotations)
	require.NoError(t, err)
	assert.Equal(t, labelledCRD, string(again), "labels and annotations already there are replaced, not repeated")
}

func TestRenameLine(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"  name: manager-role\n":                "  name: openeverest-controller\n",
		"  name: manager-rolebinding\n":         "  name: openeverest-controller\n",
		"  name: controller-manager":            "  name: openeverest-controller",
		"  name: controller-manager-extra\n":    "  name: controller-manager-extra\n",
		"  name: leader-election-role\n":        "  name: openeverest-controller-leader-election\n",
		"  name: leader-election-role-extra\n":  "  name: leader-election-role-extra\n",
		"  namespace: system\n":                 "  namespace: {{ .Release.Namespace }}\n",
		"  name: builtin-manifests-rolebinding": "  name: openeverest-controller-builtin-manifests",
		"  name: metrics-reader\n":              "  name: openeverest-metrics-reader\n",
	} {
		assert.Equal(t, want, renameLine(in), in)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	chart := filepath.Join(root, "chart")
	write := func(path, data string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	}
	write(filepath.Join(chart, crdsChart, "Chart.yaml"), "name: openeverest-crds\nappVersion: 2.1.0\n")
	write(filepath.Join(chart, crdsChart, "templates", "_helpers.tpl"), "{{/* kept */}}\n")
	write(filepath.Join(chart, crdsChart, "templates", "gone.yaml"), "stale\n")
	require.NoError(t, os.MkdirAll(filepath.Join(chart, "crds"), 0o750))
	require.NoError(t, os.Symlink("../"+crdsChart+"/templates/gone.yaml", filepath.Join(chart, "crds", "gone.yaml")))
	write(filepath.Join(chart, "templates", "backupstorageclasses", "gone.yaml"), "stale\n")

	crds := filepath.Join(root, "crd")
	write(filepath.Join(crds, "apiextensions.k8s.io_v1_customresourcedefinition_widgets.yaml"), crd)
	rbac := filepath.Join(root, "rbac")
	for _, tpl := range controllerTemplates() {
		write(filepath.Join(rbac, "x"+tpl.suffix), "metadata:\n  name: controller-manager\n  namespace: system\n")
	}
	classes := filepath.Join(root, "bsc")
	write(filepath.Join(classes, "backup.openeverest.io_v1_backupstorageclass_s3.yaml"), "kind: BackupStorageClass\n")

	require.NoError(t, run(chart, crds, rbac, classes))

	name := "apiextensions.k8s.io_v1_customresourcedefinition_widgets.yaml"
	assert.Equal(t, labelledCRD, read(t, filepath.Join(chart, crdsChart, "templates", name)))
	target, err := os.Readlink(filepath.Join(chart, "crds", name))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("..", crdsChart, "templates", name), target)
	assert.FileExists(t, filepath.Join(chart, crdsChart, "templates", "_helpers.tpl"))
	assert.NoFileExists(t, filepath.Join(chart, crdsChart, "templates", "gone.yaml"))
	_, err = os.Lstat(filepath.Join(chart, "crds", "gone.yaml"))
	require.ErrorIs(t, err, os.ErrNotExist)

	assert.Equal(t, "{{- if .Values.controller.enabled }}\n"+generatedHeader("config/rbac/")+
		"metadata:\n  labels:\n    {{- include \"openeverest.labels\" (list $ \"controller\") | nindent 4 }}\n"+
		"  name: openeverest-controller\n  namespace: {{ .Release.Namespace }}\n{{- end }}\n",
		read(t, filepath.Join(chart, "templates", "openeverest-controller", "serviceaccount.yaml")))

	assert.Equal(t, generatedHeader("config/backupstorageclasses/")+"kind: BackupStorageClass\n",
		read(t, filepath.Join(chart, "templates", "backupstorageclasses", "s3.yaml")))
	assert.NoFileExists(t, filepath.Join(chart, "templates", "backupstorageclasses", "gone.yaml"))

	require.NoError(t, os.Remove(filepath.Join(rbac, "x"+controllerTemplates()[0].suffix)))
	require.ErrorContains(t, run(chart, crds, rbac, classes), controllerTemplates()[0].template,
		"a template whose source is gone fails the run")
}

func TestInReleaseNamespace(t *testing.T) {
	t.Parallel()
	role := "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: leader-election-role\nrules: []\n"
	assert.Equal(t,
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  namespace: system\n  name: leader-election-role\nrules: []\n",
		inReleaseNamespace(role), "a Role without a namespace")
	inSystem := "kind: RoleBinding\nmetadata:\n  name: x\n  namespace: system\n"
	assert.Equal(t, inSystem, inReleaseNamespace(inSystem), "an object with a namespace")
	clusterRole := "kind: ClusterRole\nmetadata:\n  name: x\n"
	assert.Equal(t, clusterRole, inReleaseNamespace(clusterRole), "a cluster-scoped object")
}

func TestWithChartLabels(t *testing.T) {
	t.Parallel()
	const labels = chartLabels
	sa := "apiVersion: v1\nkind: ServiceAccount\nmetadata:\n  labels:\n    app.kubernetes.io/managed-by: kustomize\n" +
		"    app.kubernetes.io/name: openeverest\n  name: controller-manager\n  namespace: system\n"
	assert.Equal(t, "apiVersion: v1\nkind: ServiceAccount\nmetadata:\n"+labels+"  name: controller-manager\n  namespace: system\n",
		withChartLabels(sa), "config/'s labels go")
	role := "kind: ClusterRole\nmetadata:\n  name: manager-role\nrules:\n- apiGroups:\n  - \"\"\n"
	assert.Equal(t, "kind: ClusterRole\nmetadata:\n"+labels+"  name: manager-role\nrules:\n- apiGroups:\n  - \"\"\n",
		withChartLabels(role), "an object without labels gets them, and the rest stays")
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a file the test wrote
	require.NoError(t, err)
	return string(data)
}
