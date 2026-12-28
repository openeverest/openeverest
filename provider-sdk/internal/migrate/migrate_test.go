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

package migrate

import (
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/txtar"

	"github.com/openeverest/openeverest/provider-sdk/v2/internal/compat"
)

const wantPrefix = "want/"

// fixture reads testdata/name.txtar: the files of a module to migrate, and
// under want/ the files the migration must leave different.
func fixture(t *testing.T, name string) (in, want map[string]string) {
	t.Helper()
	ar, err := txtar.ParseFile(filepath.Join("testdata", name+".txtar"))
	require.NoError(t, err)
	in, want = map[string]string{}, map[string]string{}
	for _, f := range ar.Files {
		if rel, ok := strings.CutPrefix(f.Name, wantPrefix); ok {
			want[rel] = string(f.Data)
		} else {
			in[f.Name] = string(f.Data)
		}
	}
	return in, want
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
	}
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	}))
	return files
}

// migrateFixture migrates a copy of the fixture name at version, and returns
// the result, the directory and the fixture.
func migrateFixture(t *testing.T, name, version string) (*Result, string, map[string]string, map[string]string) {
	t.Helper()
	in, want := fixture(t, name)
	dir := t.TempDir()
	writeTree(t, dir, in)
	res, err := Run(Options{Dir: dir, Version: version})
	require.NoError(t, err)
	return res, dir, in, want
}

// assertTree checks that dir holds the files of in, changed as want says.
func assertTree(t *testing.T, dir string, in, want map[string]string) {
	t.Helper()
	got := readTree(t, dir)
	expected := map[string]string{}
	for rel, data := range in {
		expected[rel] = data
	}
	for rel, data := range want {
		expected[rel] = data
	}
	for rel, data := range expected {
		if assert.Contains(t, got, rel) {
			assert.Equal(t, data, got[rel], rel)
		}
	}
	for rel := range got {
		assert.Contains(t, expected, rel, "unexpected file %s", rel)
	}
}

func TestMigrateProvider(t *testing.T) {
	res, dir, in, want := migrateFixture(t, "provider", "v2.1.0")
	assertTree(t, dir, in, want)

	var changed []string
	for _, c := range res.Changes {
		changed = append(changed, c.Path)
	}
	assert.Equal(t, []string{
		ConfigFile,
		"gen.go",
		"go.mod",
		"internal/openeverestcompat/s3client.go",
		"internal/openeverestcompat/storage.go",
		"internal/provider/importer.go",
		"internal/provider/leftovers.go",
		"internal/provider/provider.go",
	}, changed)

	var problems []string
	for _, p := range res.Problems {
		problems = append(problems, p.Pos)
	}
	assert.Equal(t, []string{
		"internal/provider/leftovers.go:5",
		"internal/provider/leftovers.go:6",
		"internal/provider/leftovers.go:11",
	}, problems)
	assert.Contains(t, res.Problems[0].Message, `go build reports "no required module provides package github.com/openeverest/openeverest/v2/pkg/kubernetes"`)
	assert.Contains(t, res.Problems[1].Message, "provider-sdk has no importable packages")
	assert.Contains(t, res.Problems[2].Message, "uses oecommon.SystemNamespace")

	var refs []string
	for _, r := range res.References {
		refs = append(refs, r.Pos)
	}
	assert.Equal(t, []string{"Makefile:2", "internal/provider/leftovers.go:17"}, refs)
	assert.Contains(t, res.References[0].Message, "reads the CRDs from "+OldCoreModule)
	assert.Equal(t, []string{"tools holds a module of its own, which was not migrated: run provider-sdk migrate there too"}, res.Warnings)
}

func TestMigrateSkipsNestedModulesOnTheNewModules(t *testing.T) {
	in, _ := fixture(t, "provider")
	in["tools/go.mod"] = "module example.com/provider-old/tools\n"
	dir := t.TempDir()
	writeTree(t, dir, in)
	res, err := Run(Options{Dir: dir, Version: "v2.1.0"})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)
}

func TestMigrateIsIdempotent(t *testing.T) {
	_, dir, _, _ := migrateFixture(t, "provider", "v2.1.0")
	before := readTree(t, dir)

	res, err := Run(Options{Dir: dir, Version: "v2.1.0"})
	require.NoError(t, err)
	assert.True(t, res.NothingToDo())
	assert.Empty(t, res.Changes)
	assert.Len(t, res.Problems, 3, "what is left to fix is reported again")
	assert.Equal(t, before, readTree(t, dir))
}

func TestMigrateAlreadyMigrated(t *testing.T) {
	_, dir, _, want := migrateFixture(t, "provider", "v2.1.0")

	// A provider on the new modules, as one scaffolded from them, needs only
	// the record of the migration.
	require.NoError(t, os.Remove(filepath.Join(dir, ConfigFile)))
	res, err := Run(Options{Dir: dir, Version: "v2.1.0"})
	require.NoError(t, err)
	require.Len(t, res.Changes, 1)
	assert.Equal(t, ConfigFile, res.Changes[0].Path)
	assert.True(t, res.Changes[0].Created)
	data, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	require.NoError(t, err)
	assert.Equal(t, want[ConfigFile], string(data))
}

func TestMigrateNeverLowersVersions(t *testing.T) {
	_, dir, _, _ := migrateFixture(t, "provider", "v2.1.0")
	before := readTree(t, dir)

	res, err := Run(Options{Dir: dir, Version: "v2.0.0"})
	require.NoError(t, err)
	assert.True(t, res.NothingToDo())
	assert.Equal(t, before, readTree(t, dir))
}

func TestMigrateRaisesVersions(t *testing.T) {
	_, dir, _, _ := migrateFixture(t, "provider", "v2.1.0")

	res, err := Run(Options{Dir: dir, Version: "v2.2.0"})
	require.NoError(t, err)
	var changed []string
	for _, c := range res.Changes {
		changed = append(changed, c.Path)
	}
	assert.Equal(t, []string{ConfigFile, "go.mod"}, changed)
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	require.NoError(t, err)
	assert.Contains(t, string(data), APIModule+" v2.2.0")
	assert.NotContains(t, string(data), "v2.1.0")
}

func TestMigrateReplaces(t *testing.T) {
	res, dir, in, want := migrateFixture(t, "replace", "v2.1.0")
	assertTree(t, dir, in, want)
	assert.Empty(t, res.Problems)
}

func TestMigrateRefusesBadInput(t *testing.T) {
	_, err := Run(Options{Dir: t.TempDir(), Version: "v2.1.0"})
	require.ErrorContains(t, err, "run provider-sdk migrate from the root of the module")

	_, err = Run(Options{Dir: t.TempDir(), Version: "latest"})
	require.ErrorContains(t, err, `version "latest" is not a module version`)
}

func TestNewPath(t *testing.T) {
	for old, want := range map[string]string{
		OldCoreModule + "/api/core/v1alpha1":           APIModule + "/core/v1",
		OldCoreModule + "/contract":                    APIModule + "/contract",
		OldCoreModule + "/contract/definitions":        APIModule + "/contract/definitions",
		OldCoreModule + "/config/crd/bases":            APIModule + "/crds",
		OldCoreModule + "/client":                      ClientModule,
		OldCoreModule + "/provider-runtime/controller": RuntimeModule + "/controller",
		OldCoreModule + "/backupstorageclasses":        StorageClassesModule,
		OldCoreModule + "/backupstorageclasses/s3":     StorageClassesModule + "/s3",
		OldCoreModule + "/pkg/common":                  "",
		OldCoreModule + "/apis":                        "",
		OldCoreModule + "/config/backupstorageclasses": "",
		OldSDKModule: "",
		"github.com/openeverest/provider-sdk-other/package": "",
	} {
		got, _, _, ok := newPath(old)
		assert.Equal(t, want != "", ok, old)
		assert.Equal(t, want, got, old)
	}
	for _, g := range []string{"backup", "common", "core", "extensions", "monitoring"} {
		got, module, oldName, ok := newPath(OldCoreModule + "/api/" + g + "/v1alpha1")
		require.True(t, ok, g)
		assert.Equal(t, APIModule+"/"+g+"/v1", got, "the %s API went to v1 in place", g)
		assert.Equal(t, APIModule, module, g)
		assert.Equal(t, "v1alpha1", oldName, "an import of the %s API without a name keeps the one the code uses", g)
	}
	assert.False(t, isOld("github.com/openeverest/provider-sdk-other"))
	assert.Equal(t, "backupstorageclasses", defaultName(StorageClassesModule))
	assert.Equal(t, "s3", defaultName(StorageClassesModule+"/s3"))
}

func TestRewriteCommands(t *testing.T) {
	for line, want := range map[string]string{
		"go run github.com/openeverest/provider-sdk@v0.5.0 generate":                                "go run " + SDKModule + "/cmd/provider-sdk@v2.1.0 generate",
		"go run github.com/openeverest/provider-sdk generate":                                       "go run " + SDKModule + "/cmd/provider-sdk generate",
		"go install github.com/openeverest/openeverest/v2/pkg/classgen/cmd/classgen@v2.0.0-alpha.2": "go install " + SDKModule + "/cmd/classgen@v2.1.0",
		"go tool provider-sdk generate":                                                             "go tool provider-sdk generate",
		"go run github.com/openeverest/provider-sdk-fork generate":                                  "go run github.com/openeverest/provider-sdk-fork generate",
	} {
		assert.Equal(t, want, rewriteCommands(line, "v2.1.0"), line)
	}
}

func TestOldRequirers(t *testing.T) {
	graph := strings.Join([]string{
		"example.com/provider " + OldCoreModule + "@v2.0.0-alpha.2",
		"example.com/provider github.com/openeverest/monitoring-pmm/api@v0.1.0",
		"github.com/openeverest/monitoring-pmm/api@v0.1.0 " + OldCoreModule + "@v2.0.0-alpha.1",
		OldSDKModule + "@v0.5.0 " + OldCoreModule + "@v2.0.0-alpha.2",
		"github.com/other/lib@v1.0.0 k8s.io/api@v0.37.4",
		"",
	}, "\n")
	assert.Equal(t, []string{
		"github.com/openeverest/monitoring-pmm/api@v0.1.0 requires " + OldCoreModule + "@v2.0.0-alpha.1",
	}, oldRequirers([]byte(graph), "example.com/provider"))
}

func TestVersionOf(t *testing.T) {
	v, err := versionOf(compat.Module{Path: APIModule, Version: "v2.1.0"})
	require.NoError(t, err)
	assert.Equal(t, "v2.1.0", v)

	v, err = versionOf(compat.Module{Path: APIModule, Version: "v2.1.0", Replace: &compat.Module{Path: "example.com/fork", Version: "v2.1.1"}})
	require.NoError(t, err)
	assert.Equal(t, "v2.1.1", v)

	_, err = versionOf(compat.Module{Path: APIModule, Version: "v2.1.0", Replace: &compat.Module{Path: "../api"}})
	require.ErrorContains(t, err, "pass --version")

	_, err = versionOf(compat.Module{Path: APIModule, Version: "(devel)"})
	require.ErrorContains(t, err, "pass --version")
}

// The compat files are written as they are: they must be formatted Go.
func TestCompatFilesAreFormatted(t *testing.T) {
	for name, src := range map[string]string{compatStorageFile: compatStorage, compatS3ClientFile: compatS3Client} {
		_, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ParseComments)
		require.NoError(t, err, name)
		formatted, err := format.Source([]byte(src))
		require.NoError(t, err, name)
		assert.Equal(t, src, string(formatted), name)
	}
}
