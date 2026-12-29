// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"bytes"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testVersions = `sets:
  - name: core
    always: true
    modules: [., api]
  - name: sdk
    modules: [provider-runtime, provider-sdk]
  - name: classes
    modules: [backupstorageclasses]
pins:
  - provider-sdk/template/go.mod.tmpl
`

// fakeRepo is a repository in memory.
type fakeRepo struct {
	files map[string]string
	// tags are the latest tag of each module directory.
	tags map[string]string
	// changed are the module directories that changed since their tag.
	changed map[string]bool
}

func (f *fakeRepo) latestTag(dir string) (string, error) { return f.tags[dir], nil }

func (f *fakeRepo) changedSince(tag, dir string, _ []string) (bool, error) {
	if f.tags[dir] != tag {
		return false, fs.ErrNotExist
	}
	return f.changed[dir], nil
}

func (f *fakeRepo) readFile(name string) ([]byte, error) {
	s, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s), nil
}

func (f *fakeRepo) writeFile(name string, data []byte) error {
	f.files[name] = string(data)
	return nil
}

func newFakeRepo() *fakeRepo {
	const dev = " v2.0.0-alpha.2.next\n"
	return &fakeRepo{
		files: map[string]string{
			"versions.yaml": testVersions,
			"go.mod": "module github.com/openeverest/openeverest/v2\n\ngo 1.27.1\n\nrequire (\n" +
				"\tgithub.com/openeverest/openeverest/api/v2" + dev +
				"\tgithub.com/openeverest/openeverest/backupstorageclasses/v2" + dev +
				"\tgithub.com/openeverest/openeverest/provider-runtime/v2" + dev +
				"\tk8s.io/api v0.37.4\n)\n\nreplace github.com/openeverest/openeverest/api/v2 => ./api\n",
			"api/go.mod": "module github.com/openeverest/openeverest/api/v2\n\ngo 1.27.1\n",
			"provider-runtime/go.mod": "module github.com/openeverest/openeverest/provider-runtime/v2\n\ngo 1.27.1\n\n" +
				"require github.com/openeverest/openeverest/api/v2" + dev,
			"provider-sdk/go.mod": "module github.com/openeverest/openeverest/provider-sdk/v2\n\ngo 1.27.1\n\nrequire (\n" +
				"\tgithub.com/openeverest/openeverest/api/v2" + dev +
				"\tgithub.com/openeverest/openeverest/provider-runtime/v2" + dev + ")\n",
			"backupstorageclasses/go.mod":       "module github.com/openeverest/openeverest/backupstorageclasses/v2\n\ngo 1.27.1\n",
			"provider-sdk/template/go.mod.tmpl": "module [[ .ModulePath ]]\n\nrequire (\n\tgithub.com/openeverest/openeverest/api/v2" + dev + "\tk8s.io/api v0.37.4\n)\n",
		},
		tags: map[string]string{
			".":                    "v2.0.0",
			"api":                  "api/v2.0.0",
			"provider-runtime":     "provider-runtime/v2.0.0",
			"provider-sdk":         "provider-sdk/v2.0.0",
			"backupstorageclasses": "backupstorageclasses/v2.0.0",
		},
		changed: map[string]bool{},
	}
}

func runOut(t *testing.T, r repo, args ...string) string {
	t.Helper()

	var out bytes.Buffer
	require.NoError(t, run(args, &out, r))
	return out.String()
}

func TestTags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		changed []string
		noTag   []string
		want    string
	}{
		{
			name: "only the core set when nothing else changed",
			want: "v2.1.0\napi/v2.1.0\n",
		},
		{
			name:    "a companion set when one of its modules changed",
			changed: []string{"provider-sdk"},
			want:    "v2.1.0\napi/v2.1.0\nprovider-runtime/v2.1.0\nprovider-sdk/v2.1.0\n",
		},
		{
			name:  "a companion set never released",
			noTag: []string{"backupstorageclasses"},
			want:  "v2.1.0\napi/v2.1.0\nbackupstorageclasses/v2.1.0\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := newFakeRepo()
			for _, dir := range tt.changed {
				r.changed[dir] = true
			}
			for _, dir := range tt.noTag {
				delete(r.tags, dir)
			}
			assert.Equal(t, tt.want, runOut(t, r, "tags", "-version", "2.1.0"))
		})
	}
}

func TestModules(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "github.com/openeverest/openeverest/v2@v2.1.0-rc.1\ngithub.com/openeverest/openeverest/api/v2@v2.1.0-rc.1\n",
		runOut(t, newFakeRepo(), "modules", "-version", "2.1.0-rc.1"))
}

func TestApply(t *testing.T) {
	t.Parallel()

	r := newFakeRepo()
	r.changed["provider-runtime"] = true

	out := runOut(t, r, "apply", "-version", "2.1.0")
	assert.Equal(t, "updated go.mod\nupdated provider-runtime/go.mod\nupdated provider-sdk/go.mod\nupdated provider-sdk/template/go.mod.tmpl\n", out)

	// The released companions at the release's version, the one kept at
	// its tag, the replace left alone.
	root := r.files["go.mod"]
	assert.Contains(t, root, "github.com/openeverest/openeverest/api/v2 v2.1.0\n")
	assert.Contains(t, root, "github.com/openeverest/openeverest/provider-runtime/v2 v2.1.0\n")
	assert.Contains(t, root, "github.com/openeverest/openeverest/backupstorageclasses/v2 v2.0.0\n")
	assert.Contains(t, root, "k8s.io/api v0.37.4\n")
	assert.Contains(t, root, "replace github.com/openeverest/openeverest/api/v2 => ./api\n")
	assert.Contains(t, r.files["provider-sdk/go.mod"], "github.com/openeverest/openeverest/provider-runtime/v2 v2.1.0\n")
	assert.Equal(t, "module [[ .ModulePath ]]\n\nrequire (\n\tgithub.com/openeverest/openeverest/api/v2 v2.1.0\n\tk8s.io/api v0.37.4\n)\n",
		r.files["provider-sdk/template/go.mod.tmpl"])

	// Applying again changes nothing.
	assert.Empty(t, runOut(t, r, "apply", "-version", "2.1.0"))
}

func TestRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		mutate  func(*fakeRepo)
		wantErr string
	}{
		{
			name:    "no version",
			args:    []string{"plan"},
			wantErr: "is not a release version",
		},
		{
			name:    "a version with a v",
			args:    []string{"plan", "-version", "v2.1.0"},
			wantErr: "is not a release version",
		},
		{
			name:    "a companion at the release already",
			args:    []string{"plan", "-version", "2.0.0"},
			wantErr: "set sdk is at v2.0.0 already, not below v2.0.0",
		},
		{
			name:    "a module listed twice",
			args:    []string{"plan", "-version", "2.1.0"},
			mutate:  func(r *fakeRepo) { r.files["versions.yaml"] += "  - name: again\n    modules: [api]\n" },
			wantErr: "versions.yaml",
		},
		{
			name:    "a pin that requires nothing",
			args:    []string{"apply", "-version", "2.1.0"},
			mutate:  func(r *fakeRepo) { r.files["provider-sdk/template/go.mod.tmpl"] = "module x\n" },
			wantErr: "requires no module of this repository",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := newFakeRepo()
			if tt.mutate != nil {
				tt.mutate(r)
			}
			require.ErrorContains(t, run(tt.args, &bytes.Buffer{}, r), tt.wantErr)
		})
	}
}
