// Copyright 2026 Google LLC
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

package golang

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/sourcetree"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tasks"
)

func TestParseVetJSON(t *testing.T) {
	input := `{}
{
	"example.com/app/a": {
		"mycheck": [
			{
				"posn": "/repo/a/a.go:10:5",
				"end": "/repo/a/a.go:10:12",
				"message": "bad construct",
				"related": [
					{
						"posn": "/repo/a/types.go:3:6",
						"end": "/repo/a/types.go:3:10",
						"message": "declared here"
					}
				]
			}
		],
		"broken": {
			"error": "internal failure"
		}
	}
}
{
	"example.com/app/a [example.com/app/a.test]": {
		"mycheck": [
			{
				"posn": "/repo/a/a.go:10:5",
				"end": "/repo/a/a.go:10:12",
				"message": "bad construct"
			},
			{
				"posn": "/repo/a/a.go:2:1",
				"end": "/repo/a/a.go:2:4",
				"message": "earlier line"
			}
		],
		"broken": {
			"error": "internal failure"
		}
	}
}`

	seen := make(map[vetDiagnosticKey]bool)
	seenErrors := make(map[string]bool)
	diagnosticsByAnalyzer := make(map[string][]vetJSONDiagnostic)
	var actionErrors []error

	if err := parseVetJSON(strings.NewReader(input), seen, seenErrors, diagnosticsByAnalyzer, &actionErrors); err != nil {
		t.Fatalf("parseVetJSON failed: %v", err)
	}

	diags := diagnosticsByAnalyzer["mycheck"]
	if len(diags) != 2 {
		t.Fatalf("expected 2 deduplicated diagnostics for mycheck, got %d: %+v", len(diags), diags)
	}
	sortVetDiagnostics(diags)
	if diags[0].Posn != "/repo/a/a.go:2:1" || diags[1].Posn != "/repo/a/a.go:10:5" {
		t.Errorf("unexpected sorted diagnostic order: %+v", diags)
	}
	if len(diags[1].Related) != 1 || diags[1].Related[0].Message != "declared here" {
		t.Errorf("expected related diagnostic to be preserved, got: %+v", diags[1].Related)
	}

	if len(actionErrors) != 1 || actionErrors[0].Error() != "broken: internal failure" {
		t.Errorf("expected 1 deduplicated action error, got: %v", actionErrors)
	}
}

func TestLintTasks_LocalLintersDiscovery(t *testing.T) {
	repoRoot := t.TempDir()
	files := map[string]string{
		"go.mod":                 "module example.com/root\n\ngo 1.27\n",
		"main.go":                "package main\n\nfunc main() {}\n",
		"linux_only_linux.go":    "package main\n",
		"sub/go.mod":             "module example.com/root/sub\n\ngo 1.27\n",
		"sub/sub.go":             "package sub\n",
		"dev/linters/go.mod":     "module example.com/root/dev/linters\n\ngo 1.27\n",
		"dev/linters/main.go":    "package main\n\nfunc main() {}\n",
		"dev/linters/a/check.go": "package a\n",
	}
	for rel, content := range files {
		full := filepath.Join(repoRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	r, err := sourcetree.Open(t.Context(), repoRoot)
	if err != nil {
		t.Fatal(err)
	}

	rootTask, err := LintTasks(r, repoRoot)
	if err != nil {
		t.Fatalf("LintTasks failed: %v", err)
	}

	children := rootTask.GetChildren()
	if len(children) != 2 {
		t.Fatalf("expected 2 top-level children (build-local-linters + go-lint-modules), got %d", len(children))
	}
	buildTask, ok := children[0].(*BuildLocalLintersTask)
	if !ok {
		t.Fatalf("expected first child to be *BuildLocalLintersTask, got %T", children[0])
	}
	lintersDir := filepath.Join(repoRoot, "dev", "linters")
	if buildTask.Dir != lintersDir {
		t.Errorf("expected BuildLocalLintersTask.Dir = %q, got %q", lintersDir, buildTask.Dir)
	}

	modulesGroup, ok := children[1].(*tasks.Group)
	if !ok || modulesGroup.Name != "go-lint-modules" || !modulesGroup.Parallel {
		t.Fatalf("expected parallel go-lint-modules group, got %#v", children[1])
	}

	byModuleDir := make(map[string]*tasks.Group)
	for _, modTask := range modulesGroup.Tasks {
		g := modTask.(*tasks.Group)
		for _, leaf := range g.Tasks {
			if vet, ok := leaf.(*GoVetTask); ok {
				byModuleDir[vet.Dir] = g
			}
		}
	}

	findLocal := func(g *tasks.Group) *LocalLintersTask {
		for _, leaf := range g.Tasks {
			if lt, ok := leaf.(*LocalLintersTask); ok {
				return lt
			}
		}
		return nil
	}
	findAnalyzers := func(g *tasks.Group) *AnalyzersTask {
		for _, leaf := range g.Tasks {
			if at, ok := leaf.(*AnalyzersTask); ok {
				return at
			}
		}
		return nil
	}

	for _, modDir := range []string{repoRoot, filepath.Join(repoRoot, "sub")} {
		g := byModuleDir[modDir]
		if g == nil {
			t.Fatalf("missing module lint group for %s", modDir)
		}
		lt := findLocal(g)
		if lt == nil {
			t.Fatalf("expected LocalLintersTask for %s", modDir)
		}
		at := findAnalyzers(g)
		if at == nil {
			t.Fatalf("expected AnalyzersTask for %s", modDir)
		}
		if !reflect.DeepEqual(lt.GOOS, at.GOOS) {
			t.Errorf("module %s: LocalLintersTask.GOOS = %v, want %v", modDir, lt.GOOS, at.GOOS)
		}
	}

	lintersGroup := byModuleDir[lintersDir]
	if lintersGroup == nil {
		t.Fatalf("expected dev/linters itself to be linted like any other module")
	}
	if findLocal(lintersGroup) != nil {
		t.Errorf("expected dev/linters module not to be passed to its own vettool")
	}

	// Linting only dev/linters should not schedule build-local-linters.
	onlyLintersTask, err := LintTasks(r.Under(lintersDir), lintersDir)
	if err != nil {
		t.Fatalf("LintTasks(dev/linters) failed: %v", err)
	}
	for _, child := range onlyLintersTask.GetChildren() {
		if _, isBuild := child.(*BuildLocalLintersTask); isBuild {
			t.Errorf("did not expect BuildLocalLintersTask when linting only dev/linters")
		}
	}
}
