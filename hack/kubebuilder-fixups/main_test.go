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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path string
		in   string
		want string
	}{
		{
			name: "untouched file",
			path: "cmd/openeverest-controller/main.go",
			in: `package main

import oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"

var _ = oecorev1.AddToScheme
`,
			want: `package main

import oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"

var _ = oecorev1.AddToScheme
`,
		},
		{
			name: "new group",
			path: "cmd/openeverest-controller/main.go",
			in: `package main

import (
	foov1 "github.com/openeverest/openeverest/v2/api/foo/v1"
	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(foov1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}
`,
			want: `package main

import (
	foov1 "github.com/openeverest/openeverest/api/v2/foo/v1"
	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(foov1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}
`,
		},
		{
			name: "new kind in an existing group",
			path: "cmd/openeverest-controller/main.go",
			in: `package main

import (
	corev1 "github.com/openeverest/openeverest/v2/api/core/v1"
	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(corev1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	_ = oecorev1.Instance{}
}
`,
			want: `package main

import (
	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	_ = oecorev1.Instance{}
}
`,
		},
		{
			name: "new kind in an existing group, under a name another package has",
			path: "cmd/openeverest-controller/main.go",
			in: `package main

import (
	corev1 "k8s.io/api/core/v1"

	corev1 "github.com/openeverest/openeverest/v2/api/core/v1"
	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	utilruntime.Must(corev1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	_ = oecorev1.Instance{}
	_ = corev1.Service{}
}
`,
			want: `package main

import (
	corev1 "k8s.io/api/core/v1"

	// +kubebuilder:scaffold:imports
	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

func init() {
	utilruntime.Must(oecorev1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	_ = oecorev1.Instance{}
	_ = corev1.Service{}
}
`,
		},
		{
			name: "webhook suite",
			path: "internal/webhook/core/v1/webhook_suite_test.go",
			in: `package v1

import (
	"path/filepath"

	corev1 "github.com/openeverest/openeverest/v2/api/core/v1"
)

var paths = []string{filepath.Join("..", "..", "..", "config", "crd", "bases")}

var _ = corev1.AddToScheme
`,
			want: `package v1

import (
	"path/filepath"

	corev1 "github.com/openeverest/openeverest/api/v2/core/v1"
)

var paths = []string{filepath.Join("..", "..", "..", "api", "crds")}

var _ = corev1.AddToScheme
`,
		},
		{
			name: "types of a kind",
			path: "api/core/v1/foo_types.go",
			in: `package v1

func init() {
	SchemeBuilder.Register(&Foo{}, &FooList{})
}
`,
			want: `package v1

func init() {
	objectTypes = append(objectTypes, &Foo{}, &FooList{})
}
`,
		},
		{
			name: "a new group-version",
			path: "api/foo/v1/groupversion_info.go",
			in: `// Copyright header.

// Package v1 contains API Schema definitions for the foo v1 API group.
// +kubebuilder:object:generate=true
// +groupName=foo.openeverest.io
package v1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	// GroupVersion is group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "foo.openeverest.io", Version: "v1"}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)
`,
			want: `// Copyright header.

// Package v1 contains API Schema definitions for the foo v1 API group.
// +kubebuilder:object:generate=true
// +groupName=foo.openeverest.io
package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "foo.openeverest.io", Version: "v1"} //nolint:gochecknoglobals // the registration API of every Kubernetes API package

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes) //nolint:gochecknoglobals // the registration API of every Kubernetes API package

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// objectTypes lists the kinds of this group-version. Each *_types.go file
// appends its kinds in init.
var objectTypes []runtime.Object //nolint:gochecknoglobals // filled in init by the *_types.go files

func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, objectTypes...)
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
`,
		},
		{
			name: "outside the api module, Register is left alone",
			path: "internal/webhook/core/v1/foo.go",
			in: `package v1

var _ = SchemeBuilder.Register
`,
			want: `package v1

var _ = SchemeBuilder.Register
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Fix(tt.path, []byte(tt.in))
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(got))
			again, err := Fix(tt.path, got)
			require.NoError(t, err)
			assert.Equal(t, string(got), string(again), "Fix is idempotent")
		})
	}
}
