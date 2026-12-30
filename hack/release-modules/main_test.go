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
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/sumdb/dirhash"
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
	// tagFiles are the files at tags, by "<tag>:<name>".
	tagFiles map[string]string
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

func (f *fakeRepo) readFileAt(tag, name string) ([]byte, error) {
	s, ok := f.tagFiles[tag+":"+name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s), nil
}

// zipSum hashes the files of dir, in the working tree or at tag, as the go
// command hashes a module zip: changing any of them changes it.
func (f *fakeRepo) zipSum(dir, modPath, version, tag string) (string, error) {
	files := f.files
	prefix := ""
	if tag != "" {
		files = f.tagFiles
		prefix = tag + ":"
	}
	contents := map[string]string{}
	for name, data := range files {
		if rest, ok := strings.CutPrefix(name, prefix+dir+"/"); ok {
			contents[modPath+"@"+version+"/"+rest] = data
		}
	}
	if len(contents) == 0 {
		return "", fs.ErrNotExist
	}
	names := make([]string, 0, len(contents))
	for name := range contents {
		names = append(names, name)
	}
	slices.Sort(names)
	return dirhash.Hash1(names, func(name string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(contents[name])), nil
	})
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
				"\tk8s.io/api v0.37.4\n)\n\nreplace (\n" +
				"\tgithub.com/openeverest/openeverest/api/v2 => ./api\n" +
				"\tgithub.com/openeverest/openeverest/backupstorageclasses/v2 => ./backupstorageclasses\n" +
				"\tgithub.com/openeverest/openeverest/provider-runtime/v2 => ./provider-runtime\n" +
				"\tk8s.io/api => k8s.io/api v0.37.3\n)\n",
			"go.sum":     "k8s.io/api v0.37.3 h1:api=\nk8s.io/api v0.37.3/go.mod h1:apimod=\n",
			"api/go.mod": "module github.com/openeverest/openeverest/api/v2\n\ngo 1.27.1\n",
			"provider-runtime/go.mod": "module github.com/openeverest/openeverest/provider-runtime/v2\n\ngo 1.27.1\n\n" +
				"require github.com/openeverest/openeverest/api/v2" + dev + "\nreplace github.com/openeverest/openeverest/api/v2 => ../api\n",
			"provider-sdk/go.mod": "module github.com/openeverest/openeverest/provider-sdk/v2\n\ngo 1.27.1\n\nrequire (\n" +
				"\tgithub.com/openeverest/openeverest/api/v2" + dev +
				"\tgithub.com/openeverest/openeverest/provider-runtime/v2" + dev + ")\n\nreplace (\n" +
				"\tgithub.com/openeverest/openeverest/api/v2 => ../api\n" +
				"\tgithub.com/openeverest/openeverest/provider-runtime/v2 => ../provider-runtime\n)\n",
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
		tagFiles: map[string]string{
			"api/v2.0.0:api/go.mod":                                   "module github.com/openeverest/openeverest/api/v2\n\ngo 1.27.1\n",
			"backupstorageclasses/v2.0.0:backupstorageclasses/go.mod": "module github.com/openeverest/openeverest/backupstorageclasses/v2\n\ngo 1.27.1\n",
			"provider-runtime/v2.0.0:provider-runtime/go.mod": "module github.com/openeverest/openeverest/provider-runtime/v2\n\ngo 1.27.1\n\n" +
				"require github.com/openeverest/openeverest/api/v2 v2.0.0\n\nreplace github.com/openeverest/openeverest/api/v2 => ../api\n",
		},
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
	assert.Contains(t, root, "\tgithub.com/openeverest/openeverest/api/v2 => ./api\n")
	assert.Contains(t, r.files["provider-sdk/go.mod"], "github.com/openeverest/openeverest/provider-runtime/v2 v2.1.0\n")
	assert.Equal(t, "module [[ .ModulePath ]]\n\nrequire (\n\tgithub.com/openeverest/openeverest/api/v2 v2.1.0\n\tk8s.io/api v0.37.4\n)\n",
		r.files["provider-sdk/template/go.mod.tmpl"])

	// Applying again changes nothing.
	assert.Empty(t, runOut(t, r, "apply", "-version", "2.1.0"))
}

// A re-run of a release finds the tags of its first run: it plans the
// same tags, rather than refusing a set at the release's version.
func TestRerun(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "v2.0.0\napi/v2.0.0\nprovider-runtime/v2.0.0\nprovider-sdk/v2.0.0\nbackupstorageclasses/v2.0.0\n",
		runOut(t, newFakeRepo(), "tags", "-version", "2.0.0"))
}

// A set the release keeps stays as its tag has it: neither its go.mod nor
// a pin in it changes, and the modules that require it require its tag.
func TestApplyKeeps(t *testing.T) {
	t.Parallel()

	r := newFakeRepo()
	before := maps.Clone(r.files)

	assert.Equal(t, "updated go.mod\n", runOut(t, r, "apply", "-version", "2.1.0"))
	for _, name := range []string{"provider-runtime/go.mod", "provider-sdk/go.mod", "provider-sdk/template/go.mod.tmpl", "backupstorageclasses/go.mod"} {
		assert.Equal(t, before[name], r.files[name], name)
	}
	assert.Contains(t, r.files["go.mod"], "github.com/openeverest/openeverest/provider-runtime/v2 v2.0.0\n")
	assert.Contains(t, r.files["go.mod"], "github.com/openeverest/openeverest/api/v2 v2.1.0\n")
}

func TestUnreplace(t *testing.T) {
	t.Parallel()

	sum := func(t *testing.T, r *fakeRepo, dir, modPath, version, tag string) string {
		t.Helper()
		h, err := r.zipSum(dir, modPath, version, tag)
		require.NoError(t, err)
		return h
	}
	goModSum := func(t *testing.T, data string) string {
		t.Helper()
		h, err := goModSum([]byte(data))
		require.NoError(t, err)
		return h
	}
	const (
		api     = "github.com/openeverest/openeverest/api/v2"
		classes = "github.com/openeverest/openeverest/backupstorageclasses/v2"
		runtime = "github.com/openeverest/openeverest/provider-runtime/v2"
	)

	t.Run("a companion tagged, another kept", func(t *testing.T) {
		t.Parallel()

		r := newFakeRepo()
		r.changed["provider-runtime"] = true
		runOut(t, r, "apply", "-version", "2.1.0")

		out := runOut(t, r, "unreplace", "-version", "2.1.0")
		// provider-runtime first: the root and provider-sdk require it.
		assert.Equal(t, "updated provider-runtime/go.mod\nupdated provider-runtime/go.sum\n"+
			"updated provider-sdk/go.mod\nupdated provider-sdk/go.sum\nupdated go.mod\nupdated go.sum\n", out)

		// The replaces of this repository's modules go; any other stays.
		for _, name := range []string{"go.mod", "provider-runtime/go.mod", "provider-sdk/go.mod"} {
			assert.NotContains(t, r.files[name], "=> ./", name)
			assert.NotContains(t, r.files[name], "=> ../", name)
		}
		assert.Contains(t, r.files["go.mod"], "replace k8s.io/api => k8s.io/api v0.37.3\n")

		// Each checksum is that of the module's final files: provider-runtime
		// is hashed after its own go.mod and go.sum were rewritten. The kept
		// classes module is hashed at its tag.
		assert.Equal(t, strings.Join([]string{
			api + " v2.1.0 " + sum(t, r, "api", api, "v2.1.0", ""),
			api + " v2.1.0/go.mod " + goModSum(t, r.files["api/go.mod"]),
			classes + " v2.0.0 " + sum(t, r, "backupstorageclasses", classes, "v2.0.0", "backupstorageclasses/v2.0.0"),
			classes + " v2.0.0/go.mod " + goModSum(t, r.tagFiles["backupstorageclasses/v2.0.0:backupstorageclasses/go.mod"]),
			runtime + " v2.1.0 " + sum(t, r, "provider-runtime", runtime, "v2.1.0", ""),
			runtime + " v2.1.0/go.mod " + goModSum(t, r.files["provider-runtime/go.mod"]),
			"k8s.io/api v0.37.3 h1:api=",
			"k8s.io/api v0.37.3/go.mod h1:apimod=",
		}, "\n")+"\n", r.files["go.sum"])
		assert.Equal(t, api+" v2.1.0 "+sum(t, r, "api", api, "v2.1.0", "")+"\n"+
			api+" v2.1.0/go.mod "+goModSum(t, r.files["api/go.mod"])+"\n", r.files["provider-runtime/go.sum"])

		// Running it again changes nothing.
		assert.Empty(t, runOut(t, r, "unreplace", "-version", "2.1.0"))
	})

	t.Run("a kept companion that requires an older core", func(t *testing.T) {
		t.Parallel()

		r := newFakeRepo()
		runOut(t, r, "apply", "-version", "2.1.0")

		assert.Equal(t, "updated go.mod\nupdated go.sum\n", runOut(t, r, "unreplace", "-version", "2.1.0"))
		// provider-runtime is kept at v2.0.0, which requires api v2.0.0: the
		// go command reads that go.mod, and selects api v2.1.0.
		root := r.files["go.sum"]
		assert.Contains(t, root, api+" v2.0.0/go.mod "+goModSum(t, r.tagFiles["api/v2.0.0:api/go.mod"])+"\n")
		assert.Contains(t, root, api+" v2.1.0 "+sum(t, r, "api", api, "v2.1.0", "")+"\n")
		assert.NotContains(t, root, api+" v2.0.0 h1:")
		assert.Contains(t, root, runtime+" v2.0.0/go.mod "+goModSum(t, r.tagFiles["provider-runtime/v2.0.0:provider-runtime/go.mod"])+"\n")
		// The kept modules keep their replaces: they are not tagged.
		assert.Contains(t, r.files["provider-runtime/go.mod"], "=> ../api")
	})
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
			name:    "a companion above the release",
			args:    []string{"plan", "-version", "2.0.0-rc.1"},
			wantErr: "set sdk is at v2.0.0 already, above v2.0.0-rc.1",
		},
		{
			name:    "a module listed twice",
			args:    []string{"plan", "-version", "2.1.0"},
			mutate:  func(r *fakeRepo) { r.files["versions.yaml"] += "  - name: again\n    modules: [api]\n" },
			wantErr: "versions.yaml",
		},
		{
			name: "a pin that requires nothing",
			args: []string{"apply", "-version", "2.1.0"},
			mutate: func(r *fakeRepo) {
				r.changed["provider-sdk"] = true
				r.files["provider-sdk/template/go.mod.tmpl"] = "module x\n"
			},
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

// gitTestRepo returns a git repository with the module example.com/m/sub/v2
// in sub, a module nested in it, and a LICENSE at the root, committed and
// tagged sub/v2.0.0.
func gitTestRepo(t *testing.T) gitRepo {
	t.Helper()

	dir := t.TempDir()
	write := func(name, data string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600))
	}
	write("LICENSE", "license\n")
	write("sub/go.mod", "module example.com/m/sub/v2\n\ngo 1.27.1\n")
	write("sub/a.go", "package sub\n")
	write("sub/nested/go.mod", "module example.com/m/sub/nested\n")
	write("sub/nested/n.go", "package nested\n")
	g := gitRepo{root: dir}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init"},
		{"tag", "sub/v2.0.0"},
	} {
		_, err := g.git(args...)
		require.NoError(t, err)
	}
	return g
}

// hash1 returns the go.sum hash of a module zip of example.com/m/sub/v2 at
// v2.1.0 that holds files.
func hash1(t *testing.T, files map[string]string) string {
	t.Helper()

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, "example.com/m/sub/v2@v2.1.0/"+name)
	}
	slices.Sort(names)
	h, err := dirhash.Hash1(names, func(name string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(files[strings.TrimPrefix(name, "example.com/m/sub/v2@v2.1.0/")])), nil
	})
	require.NoError(t, err)
	return h
}

func TestGitZipSum(t *testing.T) {
	t.Parallel()

	g := gitTestRepo(t)
	const m = "example.com/m/sub/v2"

	// At a tag: the module's files and the root's LICENSE, not the nested
	// module's.
	files := map[string]string{"go.mod": "module example.com/m/sub/v2\n\ngo 1.27.1\n", "a.go": "package sub\n", "LICENSE": "license\n"}
	got, err := g.zipSum("sub", m, "v2.1.0", "sub/v2.0.0")
	require.NoError(t, err)
	assert.Equal(t, hash1(t, files), got)

	// From the working tree: a tracked file as it is there, a staged new
	// file, and no untracked one; the index stays as it was.
	require.NoError(t, os.WriteFile(filepath.Join(g.root, "sub/a.go"), []byte("package sub // changed\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(g.root, "sub/b.go"), []byte("package sub\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(g.root, "sub/untracked.go"), []byte("package sub\n"), 0o600))
	_, err = g.git("add", "sub/b.go")
	require.NoError(t, err)
	files["a.go"] = "package sub // changed\n"
	files["b.go"] = "package sub\n"
	got, err = g.zipSum("sub", m, "v2.1.0", "")
	require.NoError(t, err)
	assert.Equal(t, hash1(t, files), got)
	status, err := g.git("status", "--porcelain")
	require.NoError(t, err)
	assert.Equal(t, " M sub/a.go\nA  sub/b.go\n?? sub/untracked.go\n", status)
}

// A keep is decided on the working tree, which holds the release's own
// edits.
func TestGitChangedSince(t *testing.T) {
	t.Parallel()

	g := gitTestRepo(t)
	changed, err := g.changedSince("sub/v2.0.0", "sub", []string{"sub/nested"})
	require.NoError(t, err)
	assert.False(t, changed)

	require.NoError(t, os.WriteFile(filepath.Join(g.root, "sub/nested/n.go"), []byte("package nested // changed\n"), 0o600))
	changed, err = g.changedSince("sub/v2.0.0", "sub", []string{"sub/nested"})
	require.NoError(t, err)
	assert.False(t, changed, "a nested module is another module")

	require.NoError(t, os.WriteFile(filepath.Join(g.root, "sub/a.go"), []byte("package sub // changed\n"), 0o600))
	changed, err = g.changedSince("sub/v2.0.0", "sub", []string{"sub/nested"})
	require.NoError(t, err)
	assert.True(t, changed)
}
