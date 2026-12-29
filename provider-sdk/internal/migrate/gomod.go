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
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// goMod is the outcome of migrating a go.mod.
type goMod struct {
	out      []byte
	changed  bool
	notes    []string
	problems []Problem
}

// migrateGoMod migrates the go.mod data: it drops the requirements on the old
// modules, requires the new modules of need, and of the commands it runs as
// tools, each at the version versionOf returns for it, and rewrites the
// tool directives of the old commands. It never lowers a version go.mod
// already requires.
func migrateGoMod(data []byte, need map[string]bool, versionOf func(string) string) (*goMod, error) {
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, fmt.Errorf("parsing go.mod: %w", err)
	}
	res := &goMod{}
	related := len(need) > 0
	need = maps.Clone(need)
	if need == nil {
		need = map[string]bool{}
	}

	for _, r := range f.Require {
		if r.Mod.Path == OldCoreModule || r.Mod.Path == OldSDKModule {
			related = true
			res.notes = append(res.notes, fmt.Sprintf("no longer requires %s %s", r.Mod.Path, r.Mod.Version))
		}
	}

	// A replace of core by a directory, a checkout of the OpenEverest
	// repository, becomes a replace of each new module by its directory.
	coreDir := ""
	var coreReplace *modfile.Line
	var oldReplaces []*modfile.Replace
	for _, r := range f.Replace {
		if r.Old.Path != OldCoreModule && r.Old.Path != OldSDKModule {
			continue
		}
		related = true
		oldReplaces = append(oldReplaces, r)
		if r.Old.Path == OldCoreModule && r.New.Version == "" && modfile.IsDirectoryPath(r.New.Path) {
			coreDir, coreReplace = r.New.Path, r.Syntax
		} else {
			res.notes = append(res.notes, fmt.Sprintf("drops replace %s => %s: replace the new modules instead",
				r.Old.Path, strings.TrimSpace(r.New.Path+" "+r.New.Version)))
		}
	}

	for _, t := range f.Tool {
		tool := t.Path
		if mod, ok := moduleOf(tool); ok {
			related = true
			need[mod] = true
			continue
		}
		if !isOld(tool) {
			continue
		}
		related = true
		moved, ok := tools[tool]
		if !ok {
			res.problems = append(res.problems, Problem{
				Pos: fmt.Sprintf("go.mod:%d", t.Syntax.Start.Line),
				Message: fmt.Sprintf("runs %s as a tool, a command of OpenEverest core that is no longer available outside core; remove it. "+
					"go tool reports \"no required module provides package %s\".", tool, tool),
			})
			continue
		}
		// Rewritten in place: AddTool would add a line at the end of the file,
		// as AddReplace does.
		t.Path = moved
		t.Syntax.Token[len(t.Syntax.Token)-1] = modfile.AutoQuote(moved)
		need[SDKModule] = true
		res.notes = append(res.notes, fmt.Sprintf("runs the tool %s instead of %s", moved, tool))
	}
	if !related {
		return res, nil
	}
	need[APIModule] = true

	// The requirements go.mod keeps, with those of the new modules.
	// SetRequireSeparateIndirect drops the others, and adds the new ones to
	// the block of direct requirements, where AddRequire would add them to the
	// last block.
	var reqs []*modfile.Require
	have := map[string]*modfile.Require{}
	for _, r := range f.Require {
		if r.Mod.Path == OldCoreModule || r.Mod.Path == OldSDKModule {
			continue
		}
		req := &modfile.Require{Mod: r.Mod, Indirect: r.Indirect}
		reqs = append(reqs, req)
		have[r.Mod.Path] = req
	}
	replaced := map[string]bool{}
	for _, r := range f.Replace {
		replaced[r.Old.Path] = true
	}
	for _, m := range newModules {
		if !need[m.path] {
			continue
		}
		version := versionOf(m.path)
		switch req, ok := have[m.path]; {
		case !ok:
			reqs = append(reqs, &modfile.Require{Mod: module.Version{Path: m.path, Version: version}})
			res.notes = append(res.notes, fmt.Sprintf("requires %s %s", m.path, version))
		case semver.Compare(req.Mod.Version, version) < 0:
			req.Mod.Version = version
			res.notes = append(res.notes, fmt.Sprintf("requires %s %s", m.path, version))
		}
		if coreDir != "" && !replaced[m.path] {
			dir := joinDir(coreDir, m.dir)
			coreReplace = addReplaceAfter(f, coreReplace, m.path, dir)
			res.notes = append(res.notes, fmt.Sprintf("replaces %s => %s, as it replaced %s => %s", m.path, dir, OldCoreModule, coreDir))
		}
	}
	for _, r := range oldReplaces {
		if err := f.DropReplace(r.Old.Path, r.Old.Version); err != nil {
			return nil, fmt.Errorf("dropping the replace of %s: %w", r.Old.Path, err)
		}
	}
	f.SetRequireSeparateIndirect(reqs)
	f.SortBlocks()
	f.Cleanup()

	out, err := f.Format()
	if err != nil {
		return nil, fmt.Errorf("formatting go.mod: %w", err)
	}
	if !bytes.Equal(out, data) {
		res.out, res.changed = out, true
	}
	return res, nil
}

// addReplaceAfter adds the replace path => dir to f after the replace line
// after, in its block if it is in one, and returns the new line. AddReplace
// would add it as a line of its own at the end of the file: it passes the
// addLine of modfile a typed nil hint, which is not nil.
func addReplaceAfter(f *modfile.File, after *modfile.Line, path, dir string) *modfile.Line {
	tokens := []string{modfile.AutoQuote(path), "=>", modfile.AutoQuote(dir)}
	for i, stmt := range f.Syntax.Stmt {
		switch stmt := stmt.(type) {
		case *modfile.Line:
			if stmt == after {
				line := &modfile.Line{Token: append([]string{"replace"}, tokens...)}
				f.Syntax.Stmt = slices.Insert(f.Syntax.Stmt, i+1, modfile.Expr(line))
				return line
			}
		case *modfile.LineBlock:
			if j := slices.Index(stmt.Line, after); j >= 0 {
				line := &modfile.Line{Token: tokens, InBlock: true}
				stmt.Line = slices.Insert(stmt.Line, j+1, line)
				return line
			}
		}
	}
	return after
}

// joinDir joins a directory of a replace directive and sub, keeping it a
// directory path: a relative one must start with ./ or ../.
func joinDir(dir, sub string) string {
	j := filepath.ToSlash(filepath.Join(dir, sub))
	if filepath.IsAbs(j) || strings.HasPrefix(j, "../") {
		return j
	}
	return "./" + j
}
