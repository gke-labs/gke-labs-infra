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

package generate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/sourcetree"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tasks"
)

func TestGetApCommand(t *testing.T) {
	cases := []struct {
		name   string
		apYAML string // empty = no .ap/ap.yaml
		want   string
	}{
		{
			name: "no config file",
			want: "go run github.com/gke-labs/gke-labs-infra/ap@latest",
		},
		{
			name:   "self",
			apYAML: `version: "!self"`,
			want:   "go run ./ap",
		},
		{
			name:   "latest",
			apYAML: `version: latest`,
			want:   "go run github.com/gke-labs/gke-labs-infra/ap@latest",
		},
		{
			name:   "empty version",
			apYAML: `version: ""`,
			want:   "go run github.com/gke-labs/gke-labs-infra/ap@latest",
		},
		{
			name:   "pinned release",
			apYAML: `version: v0.12.3`,
			want:   "go run github.com/gke-labs/gke-labs-infra/ap@v0.12.3",
		},
		{
			name:   "pinned pseudo-version",
			apYAML: `version: v0.0.0-20260718102101-abcdef123456`,
			want:   "go run github.com/gke-labs/gke-labs-infra/ap@v0.0.0-20260718102101-abcdef123456",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.apYAML != "" {
				if err := os.MkdirAll(filepath.Join(root, ".ap"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "ap.yaml"), []byte(tc.apYAML+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := GetApCommand(root)
			if err != nil {
				t.Fatalf("GetApCommand: %v", err)
			}
			if got != tc.want {
				t.Errorf("GetApCommand = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoadPresubmitSkipPatterns(t *testing.T) {
	cases := []struct {
		name    string
		apYAML  string // empty = no .ap/ap.yaml
		want    []string
		wantErr bool
	}{
		{
			name: "no config file",
			want: nil,
		},
		{
			name:   "config without presubmits",
			apYAML: `version: latest`,
			want:   nil,
		},
		{
			name: "patterns",
			apYAML: `version: latest
presubmits:
  skipIfOnlyChanged:
  - docs/*
  - README.md
  - "*.md"`,
			want: []string{"docs/*", "README.md", "*.md"},
		},
		{
			name: "rejects shell metacharacters",
			apYAML: `presubmits:
  skipIfOnlyChanged:
  - "docs/*;rm -rf"`,
			wantErr: true,
		},
		{
			name: "rejects empty pattern",
			apYAML: `presubmits:
  skipIfOnlyChanged:
  - ""`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.apYAML != "" {
				if err := os.MkdirAll(filepath.Join(root, ".ap"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "ap.yaml"), []byte(tc.apYAML+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := loadPresubmitSkipPatterns(root)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("loadPresubmitSkipPatterns = %v, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadPresubmitSkipPatterns: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("loadPresubmitSkipPatterns = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("pattern[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestPresubmitScriptsWithoutSkipConfig guards byte-stability for
// repos that don't opt in: without presubmits.skipIfOnlyChanged the
// generated scripts must not contain the guard, so existing consumer
// repos see no diff from ap-verify-generate.
// writeTestHeadersConfig writes the minimal .ap/headers.yaml the
// script generators need to render file headers.
func writeTestHeadersConfig(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".ap"), 0755); err != nil {
		t.Fatal(err)
	}
	headersYAML := "license: apache-2.0\ncopyrightHolder: Google LLC\n"
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "headers.yaml"), []byte(headersYAML), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPresubmitScriptsWithoutSkipConfig(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runApTestGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runApTestGenerator: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dev", "ci", "presubmits", "ap-test"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if !strings.HasPrefix(script, "#!/usr/bin/env -S ap bash\n# Code generated by ap generate. DO NOT EDIT.\n") {
		t.Errorf("expected ap bash shebang and generated header; got:\n%s", script)
	}
	if strings.Contains(script, "skipIfOnlyChanged") {
		t.Errorf("guard emitted without config:\n%s", script)
	}
	if strings.Contains(script, "REPO_ROOT") || strings.Contains(script, "go run") {
		t.Errorf("unexpected REPO_ROOT or go run boilerplate:\n%s", script)
	}
	if !strings.HasSuffix(script, "set -o errexit -o nounset -o pipefail\n\nap test //...\n") {
		t.Errorf("expected set options and direct ap call; got:\n%s", script)
	}
}

func TestPresubmitScriptsWithSkipConfig(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)
	apYAML := `presubmits:
  skipIfOnlyChanged:
  - docs/*
  - README.md
`
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "ap.yaml"), []byte(apYAML), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runApTestGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runApTestGenerator: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dev", "ci", "presubmits", "ap-test"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if !strings.Contains(script, "docs/*|README.md) ;;") {
		t.Errorf("expected case patterns in guard; got:\n%s", script)
	}
	if !strings.Contains(script, `if [[ "${GITHUB_EVENT_NAME:-}" == "pull_request"`) {
		t.Errorf("expected pull_request gate in guard; got:\n%s", script)
	}
	// The guard must precede the actual work so the skip avoids it.
	if guardIdx, runIdx := strings.Index(script, "skipIfOnlyChanged"), strings.Index(script, "ap test //..."); guardIdx < 0 || runIdx < 0 || guardIdx > runIdx {
		t.Errorf("guard not placed before the test invocation:\n%s", script)
	}
}

// TestPinnedActionRefs guards the org hash-pin policy: generated
// workflows must reference actions by full commit SHA, never by a
// mutable tag.
func TestPinnedActionRefs(t *testing.T) {
	for _, ref := range []string{actionCheckout, actionSetupGo, actionSetupAp, actionUploadArtifact, actionCacheRestore, actionCacheSave} {
		at := strings.Index(ref, "@")
		if at < 0 {
			t.Errorf("action ref %q has no @", ref)
			continue
		}
		rest := ref[at+1:]
		sha, _, _ := strings.Cut(rest, " ")
		if len(sha) != 40 {
			t.Errorf("action ref %q is not pinned to a full 40-char commit SHA (got %q)", ref, sha)
		}
		if !strings.Contains(rest, "# ratchet:") {
			t.Errorf("action ref %q missing ratchet version comment", ref)
		}
	}
}

func TestGithubActionsWorkflowArtifactUpload(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)

	presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
	if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Create presubmit scripts: one without test/e2e in name (e.g. ap-posix or ap-lint), one with.
	for _, script := range []string{"ap-posix", "ap-test"} {
		path := filepath.Join(presubmitsDir, script)
		if err := fileutils.WriteFileAtomic(t.Context(), path, []byte("#!/bin/bash\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	scopes := []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}
	if err := runGithubActionsGenerator(t.Context(), r, root, scopes); err != nil {
		t.Fatalf("runGithubActionsGenerator: %v", err)
	}

	workflowPath := filepath.Join(root, ".github", "workflows", "ci-presubmits.yaml")
	b, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)

	for _, job := range []string{"ap-posix", "ap-test"} {
		expectedStep := fmt.Sprintf(`      - name: Upload artifacts
        if: always()
        uses: %s
        with:
          name: artifacts-%s
          path: /tmp/artifacts
          if-no-files-found: ignore`, actionUploadArtifact, job)
		if !strings.Contains(content, expectedStep) {
			t.Errorf("job %s missing expected artifact upload step in workflow:\n%s", job, content)
		}
	}
}

func TestGithubActionsWorkflowLayerCache(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)

	presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
	if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
		t.Fatal(err)
	}

	for _, script := range []string{"ap-build", "ap-test"} {
		if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(presubmitsDir, script), []byte("#!/bin/bash\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runGithubActionsGenerator(t.Context(), r, root, []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}); err != nil {
		t.Fatalf("runGithubActionsGenerator: %v", err)
	}

	b, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci-presubmits.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)

	expectedRestore := fmt.Sprintf(`      - name: Restore image layer cache
        id: restore-layer-cache
        uses: %s
        with:
          path: ${{ runner.temp }}/ap-layer-cache
          key: ap-layer-cache-${{ runner.os }}-
          restore-keys: |
            ap-layer-cache-${{ runner.os }}-`, actionCacheRestore)

	expectedSave := fmt.Sprintf(`      - name: Save image layer cache
        if: github.event_name == 'push' && github.ref == format('refs/heads/{0}', github.event.repository.default_branch) && env.AP_LAYER_CACHE_KEY != '' && steps.restore-layer-cache.outputs.cache-matched-key != env.AP_LAYER_CACHE_KEY
        uses: %s
        with:
          path: ${{ runner.temp }}/ap-layer-cache
          key: ${{ env.AP_LAYER_CACHE_KEY }}`, actionCacheSave)

	if !strings.Contains(content, expectedRestore) {
		t.Errorf("workflow missing expected restore step:\n%s", content)
	}
	if !strings.Contains(content, expectedSave) {
		t.Errorf("workflow missing expected save step:\n%s", content)
	}
}

func TestPresubmitScriptsWithoutHeadersConfig(t *testing.T) {
	root := t.TempDir()
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runApTestGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runApTestGenerator should succeed without headers.yaml: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dev", "ci", "presubmits", "ap-test"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if !strings.HasPrefix(script, "#!/usr/bin/env -S ap bash\n# Code generated by ap generate. DO NOT EDIT.\n\nset -o errexit -o nounset -o pipefail\n") {
		t.Errorf("expected script without header to start directly with shebang and set options, got:\n%s", script)
	}
}

func TestPresubmitScriptsWithLicenseNone(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".ap"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "headers.yaml"), []byte("license: none\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := runApTestGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runApTestGenerator should succeed with license: none: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dev", "ci", "presubmits", "ap-test"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if !strings.HasPrefix(script, "#!/usr/bin/env -S ap bash\n# Code generated by ap generate. DO NOT EDIT.\n\nset -o errexit -o nounset -o pipefail\n") {
		t.Errorf("expected script with license: none to start directly with shebang and set options, got:\n%s", script)
	}
}

func TestGenerateTasks_DevTasks(t *testing.T) {
	root := t.TempDir()
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	scopes := []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}

	// 1. dev/tasks does not exist -> should succeed
	task, err := GenerateTasks(root, scopes)
	if err != nil {
		t.Fatalf("unexpected error when dev/tasks does not exist: %v", err)
	}
	if task == nil {
		t.Fatal("expected non-nil task")
	}

	// 2. dev/tasks has a script -> should succeed
	tasksDir := filepath.Join(root, "dev", "tasks")
	if err := os.MkdirAll(tasksDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(tasksDir, "generate-foo"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}

	sourcetree.ResetCache()
	r, err = sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	scopes = []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}

	task, err = GenerateTasks(root, scopes)
	if err != nil {
		t.Fatalf("unexpected error with dev/tasks script: %v", err)
	}
	if task == nil {
		t.Fatal("expected non-nil task")
	}
}

func TestGenerateIdempotence(t *testing.T) {
	root := t.TempDir()

	// Set up a repo with a Go module and no generated presubmit scripts
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.26\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	writeTestHeadersConfig(t, root)

	// Add one hand-written presubmit script
	presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
	if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(presubmitsDir, "check-foo"), []byte("#!/bin/bash\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}

	snapshot := func() map[string]string {
		files := make(map[string]string)
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if !info.IsDir() {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				files[rel] = string(data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}

	// Run 1: initial generate
	sourcetree.ResetCache()
	r1, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	scope1 := tasks.NewTaskContext(root, root, r1)
	task1, err := GenerateTasks(root, []*tasks.TaskContext{scope1})
	if err != nil {
		t.Fatalf("GenerateTasks run 1 failed: %v", err)
	}
	if err := task1.Run(t.Context(), scope1); err != nil {
		t.Fatalf("task1.Run failed: %v", err)
	}

	snap1 := snapshot()

	// Verify that run 1 produced ci-presubmits.yaml containing the generated presubmits
	workflow, ok := snap1[filepath.Join(".github", "workflows", "ci-presubmits.yaml")]
	if !ok {
		t.Fatal("expected .github/workflows/ci-presubmits.yaml to be generated in run 1")
	}
	for _, expectedJob := range []string{"check-foo", "ap-verify-generate", "ap-test", "ap-lint"} {
		if !strings.Contains(workflow, expectedJob) {
			t.Errorf("run 1 workflow missing job %q", expectedJob)
		}
	}

	// Run 2: generate again
	sourcetree.ResetCache()
	r2, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	scope2 := tasks.NewTaskContext(root, root, r2)
	task2, err := GenerateTasks(root, []*tasks.TaskContext{scope2})
	if err != nil {
		t.Fatalf("GenerateTasks run 2 failed: %v", err)
	}
	if err := task2.Run(t.Context(), scope2); err != nil {
		t.Fatalf("task2.Run failed: %v", err)
	}

	snap2 := snapshot()

	// Assert nothing changed between run 1 and run 2
	if len(snap1) != len(snap2) {
		t.Fatalf("file count mismatch: run 1 had %d files, run 2 had %d files", len(snap1), len(snap2))
	}
	for file, content1 := range snap1 {
		content2, ok := snap2[file]
		if !ok {
			t.Errorf("file %s was removed in run 2", file)
			continue
		}
		if content1 != content2 {
			t.Errorf("file %s changed between run 1 and run 2:\n--- run 1 ---\n%s\n--- run 2 ---\n%s", file, content1, content2)
		}
	}
	for file := range snap2 {
		if _, ok := snap1[file]; !ok {
			t.Errorf("file %s was added in run 2", file)
		}
	}
}

func TestAuditGeneratedGeneratorOptIn(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)

	scriptPath := filepath.Join(root, "dev", "ci", "presubmits", "ap-audit-generated")
	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Without auditGenerated configured: script should not exist
	if err := runAuditGeneratedGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runAuditGeneratedGenerator failed: %v", err)
	}
	if _, err := os.Stat(scriptPath); err == nil {
		t.Fatalf("expected ap-audit-generated NOT to exist when not configured")
	}

	// 2. With auditGenerated: true: script should be generated
	apYAML := `version: "!self"
generate:
  auditGenerated: true
`
	if err := os.WriteFile(filepath.Join(root, ".ap", "ap.yaml"), []byte(apYAML), 0644); err != nil {
		t.Fatal(err)
	}

	if err := runAuditGeneratedGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runAuditGeneratedGenerator with auditGenerated=true failed: %v", err)
	}

	b, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("expected ap-audit-generated to be generated: %v", err)
	}
	content := string(b)
	if !strings.Contains(content, "ap generate --audit-generated --strict //...") {
		t.Errorf("expected script to run ap generate --audit-generated --strict //..., got:\n%s", content)
	}

	// 3. When auditGenerated is disabled, script is cleaned up
	apYAMLDisabled := `version: "!self"
generate:
  auditGenerated: false
`
	if err := os.WriteFile(filepath.Join(root, ".ap", "ap.yaml"), []byte(apYAMLDisabled), 0644); err != nil {
		t.Fatal(err)
	}
	if err := runAuditGeneratedGenerator(t.Context(), r, root); err != nil {
		t.Fatalf("runAuditGeneratedGenerator with auditGenerated=false failed: %v", err)
	}
	if _, err := os.Stat(scriptPath); err == nil {
		t.Fatalf("expected ap-audit-generated to be removed when disabled")
	}
}

func TestIsGeneratedByApGenerate(t *testing.T) {
	root := t.TempDir()

	cases := []struct {
		name     string
		content  string
		expected bool
	}{
		{
			name: "standard ap generate header",
			content: `#!/bin/bash
# Code generated by ap generate. DO NOT EDIT.

set -o errexit
`,
			expected: true,
		},
		{
			name: "legacy generated by ap generate header",
			content: `#!/bin/bash
# Generated by ap generate. DO NOT EDIT.

set -o errexit
`,
			expected: true,
		},
		{
			name: "hand coded e2e script",
			content: `#!/bin/bash
export E2E_IP_FAMILY=dual
go run github.com/gke-labs/gke-labs-infra/ap@latest e2e .
`,
			expected: false,
		},
		{
			name: "generated by another tool",
			content: `#!/bin/bash
# Code generated by protoc-gen-go. DO NOT EDIT.
`,
			expected: false,
		},
		{
			name: "custom comments without generated header",
			content: `#!/bin/bash
# DO NOT EDIT manually
# Run ap generate after editing
`,
			expected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filePath := filepath.Join(root, tc.name+".sh")
			if err := os.WriteFile(filePath, []byte(tc.content), 0755); err != nil {
				t.Fatal(err)
			}
			got, err := isGeneratedByApGenerate(filePath)
			if err != nil {
				t.Fatalf("isGeneratedByApGenerate failed: %v", err)
			}
			if got != tc.expected {
				t.Errorf("isGeneratedByApGenerate = %v, want %v", got, tc.expected)
			}
		})
	}

	// Non-existent file
	got, err := isGeneratedByApGenerate(filepath.Join(root, "does-not-exist.sh"))
	if err != nil {
		t.Fatalf("unexpected error on non-existent file: %v", err)
	}
	if got {
		t.Errorf("expected false for non-existent file")
	}
}

func TestApE2eGenerator_PreservesHandCodedScripts(t *testing.T) {
	root := t.TempDir()
	writeTestHeadersConfig(t, root)

	presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
	if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Create a stale generated ap-e2e-* script
	staleContent := `#!/bin/bash
# Code generated by ap generate. DO NOT EDIT.

set -o errexit
set -o nounset
set -o pipefail

REPO_ROOT="$(git rev-parse --show-toplevel)"
cd "${REPO_ROOT}"

# Run e2e tests
go run ./ap e2e stale
`
	stalePath := filepath.Join(presubmitsDir, "ap-e2e-stale")
	if err := os.WriteFile(stalePath, []byte(staleContent), 0755); err != nil {
		t.Fatal(err)
	}

	// 2. Create a hand-coded ap-e2e-dual script
	dualContent := `#!/bin/bash
export E2E_IP_FAMILY=dual
go run github.com/gke-labs/gke-labs-infra/ap@latest e2e .
`
	dualPath := filepath.Join(presubmitsDir, "ap-e2e-dual")
	if err := os.WriteFile(dualPath, []byte(dualContent), 0755); err != nil {
		t.Fatal(err)
	}

	r, err := sourcetree.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}

	// Create an active e2e task for the root
	scope := tasks.NewTaskContext(root, root, r)
	scope.E2ETasks = []tasks.Task{
		&tasks.TaskScript{
			Name: "test-e2e",
			Root: root,
			Path: filepath.Join(root, "dev", "tasks", "test-e2e"),
		},
	}

	// Run ap-e2e generator
	if err := runApE2eGenerator(t.Context(), r, root, []*tasks.TaskContext{scope}); err != nil {
		t.Fatalf("runApE2eGenerator failed: %v", err)
	}

	// Verify that the stale generated file was removed
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("expected %s to be removed, got err: %v", stalePath, err)
	}

	// Verify that the hand-coded script was preserved intact
	dualActual, err := os.ReadFile(dualPath)
	if err != nil {
		t.Fatalf("expected %s to be preserved: %v", dualPath, err)
	}
	if string(dualActual) != dualContent {
		t.Errorf("content of %s modified: got %q, want %q", dualPath, string(dualActual), dualContent)
	}

	// Verify that the active e2e task script was generated
	activePath := filepath.Join(presubmitsDir, "ap-e2e")
	if _, err := os.Stat(activePath); err != nil {
		t.Errorf("expected %s to be generated: %v", activePath, err)
	}

	// Verify that runGithubActionsGenerator includes both active and hand-coded jobs
	if err := runGithubActionsGenerator(t.Context(), r, root, []*tasks.TaskContext{scope}); err != nil {
		t.Fatalf("runGithubActionsGenerator failed: %v", err)
	}
	workflowPath := filepath.Join(root, ".github", "workflows", "ci-presubmits.yaml")
	workflowBytes, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("failed to read workflow file: %v", err)
	}
	workflow := string(workflowBytes)
	if !strings.Contains(workflow, "  ap-e2e:") {
		t.Errorf("workflow missing job ap-e2e:\n%s", workflow)
	}
	if !strings.Contains(workflow, "  ap-e2e-dual:") {
		t.Errorf("workflow missing job ap-e2e-dual:\n%s", workflow)
	}
	if strings.Contains(workflow, "ap-e2e-stale") {
		t.Errorf("workflow should not contain ap-e2e-stale:\n%s", workflow)
	}
}

func TestGithubActionsWorkflowTestArchitectures(t *testing.T) {
	generateWorkflow := func(t *testing.T, apYAML string) (string, error) {
		t.Helper()
		root := t.TempDir()
		writeTestHeadersConfig(t, root)
		if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.26\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if apYAML != "" {
			if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "ap.yaml"), []byte(apYAML), 0644); err != nil {
				t.Fatal(err)
			}
		}

		presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
		if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
			t.Fatal(err)
		}
		for _, script := range []string{"ap-build", "ap-e2e", "ap-lint", "ap-test"} {
			if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(presubmitsDir, script), []byte("#!/bin/bash\nexit 0\n"), 0755); err != nil {
				t.Fatal(err)
			}
		}

		r, err := sourcetree.Open(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		scopes := []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}
		if err := runGithubActionsGenerator(t.Context(), r, root, scopes); err != nil {
			return "", err
		}

		b, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci-presubmits.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b), nil
	}

	expectedTestJob := func(jobName, runner string) string {
		return fmt.Sprintf(`  %s:
    runs-on: %s
    env:
      ARTIFACTS: /tmp/artifacts
    steps:
      - name: Checkout code
        uses: %s
        with:
          # Presubmit scripts never push; don't leave the token in
          # .git/config (zizmor: artipacked).
          persist-credentials: false

      - name: Setup Go
        uses: %s
        with:
          go-version-file: 'go.mod'

      - name: Setup ap
        uses: %s
        with:
          version: latest

      - name: Run %s
        run: ./dev/ci/presubmits/ap-test

      - name: Upload artifacts
        if: always()
        uses: %s
        with:
          name: artifacts-%s
          path: /tmp/artifacts
          if-no-files-found: ignore`, jobName, runner, actionCheckout, actionSetupGo, actionSetupAp, jobName, actionUploadArtifact, jobName)
	}

	// 1. Default (omitted): single amd64 ap-test job on ubuntu-latest.
	defaultWorkflow, err := generateWorkflow(t, "")
	if err != nil {
		t.Fatalf("default workflow generation failed: %v", err)
	}
	if !strings.Contains(defaultWorkflow, expectedTestJob("ap-test", runnerAMD64)) {
		t.Errorf("default workflow missing expected amd64 ap-test job:\n%s", defaultWorkflow)
	}
	if strings.Contains(defaultWorkflow, "ap-test-arm64") || strings.Contains(defaultWorkflow, runnerARM64) {
		t.Errorf("default workflow should not include arm64 job:\n%s", defaultWorkflow)
	}

	// 2. Single-arch amd64: byte-identical to default.
	amd64Workflow, err := generateWorkflow(t, "test:\n  architectures:\n    - amd64\n")
	if err != nil {
		t.Fatalf("amd64 workflow generation failed: %v", err)
	}
	if amd64Workflow != defaultWorkflow {
		t.Errorf("explicit [amd64] workflow differs from default:\n--- got ---\n%s\n--- want ---\n%s", amd64Workflow, defaultWorkflow)
	}

	// 3. Single-arch arm64: emits ap-test-arm64 on ubuntu-24.04-arm; no amd64 ap-test; other jobs stay on ubuntu-latest.
	arm64Workflow, err := generateWorkflow(t, "test:\n  architectures:\n    - arm64\n")
	if err != nil {
		t.Fatalf("arm64 workflow generation failed: %v", err)
	}
	if !strings.Contains(arm64Workflow, "permissions:\n  contents: read\n") {
		t.Errorf("arm64 workflow missing least-privilege permissions:\n%s", arm64Workflow)
	}
	if !strings.Contains(arm64Workflow, expectedTestJob("ap-test-arm64", runnerARM64)) {
		t.Errorf("arm64 workflow missing expected ap-test-arm64 job:\n%s", arm64Workflow)
	}
	if strings.Contains(arm64Workflow, "  ap-test:\n") {
		t.Errorf("arm64-only workflow should not emit amd64 ap-test job:\n%s", arm64Workflow)
	}
	for _, otherJob := range []string{"ap-build", "ap-e2e", "ap-lint"} {
		expectedHeader := fmt.Sprintf("  %s:\n    runs-on: %s\n", otherJob, runnerAMD64)
		if !strings.Contains(arm64Workflow, expectedHeader) {
			t.Errorf("arm64 workflow should keep %s on %s:\n%s", otherJob, runnerAMD64, arm64Workflow)
		}
	}

	// 4. Multi-arch [amd64, arm64]: emits both ap-test and ap-test-arm64; other jobs stay on ubuntu-latest.
	multiArchWorkflow, err := generateWorkflow(t, "test:\n  architectures:\n    - amd64\n    - arm64\n")
	if err != nil {
		t.Fatalf("multi-arch workflow generation failed: %v", err)
	}
	if !strings.Contains(multiArchWorkflow, expectedTestJob("ap-test", runnerAMD64)) {
		t.Errorf("multi-arch workflow missing expected amd64 ap-test job:\n%s", multiArchWorkflow)
	}
	if !strings.Contains(multiArchWorkflow, expectedTestJob("ap-test-arm64", runnerARM64)) {
		t.Errorf("multi-arch workflow missing expected arm64 ap-test-arm64 job:\n%s", multiArchWorkflow)
	}
	if strings.Index(multiArchWorkflow, "  ap-test:\n") > strings.Index(multiArchWorkflow, "  ap-test-arm64:\n") {
		t.Errorf("expected ap-test before ap-test-arm64 in workflow:\n%s", multiArchWorkflow)
	}
	for _, otherJob := range []string{"ap-build", "ap-e2e", "ap-lint"} {
		expectedHeader := fmt.Sprintf("  %s:\n    runs-on: %s\n", otherJob, runnerAMD64)
		if !strings.Contains(multiArchWorkflow, expectedHeader) {
			t.Errorf("multi-arch workflow should keep %s on %s:\n%s", otherJob, runnerAMD64, multiArchWorkflow)
		}
	}

	// 5. Reversed [arm64, amd64]: deterministic output byte-identical to [amd64, arm64].
	reversedWorkflow, err := generateWorkflow(t, "test:\n  architectures:\n    - arm64\n    - amd64\n")
	if err != nil {
		t.Fatalf("reversed multi-arch workflow generation failed: %v", err)
	}
	if reversedWorkflow != multiArchWorkflow {
		t.Errorf("reversed [arm64, amd64] workflow differs from [amd64, arm64]:\n--- got ---\n%s\n--- want ---\n%s", reversedWorkflow, multiArchWorkflow)
	}

	// 6. Unknown architecture fails generation.
	if _, err := generateWorkflow(t, "test:\n  architectures:\n    - ppc64le\n"); err == nil {
		t.Fatalf("expected error for unknown architecture ppc64le, got nil")
	}
}

func TestGithubActionsWorkflowSetupAp(t *testing.T) {
	cases := []struct {
		name        string
		apYAML      string
		wantUses    string
		wantVersion string
	}{
		{
			name:        "default",
			wantUses:    actionSetupAp,
			wantVersion: "latest",
		},
		{
			name:        "self",
			apYAML:      "version: \"!self\"\n",
			wantUses:    "./actions/setup-ap",
			wantVersion: "./ap",
		},
		{
			name:        "pinned release",
			apYAML:      "version: v0.12.3\n",
			wantUses:    actionSetupAp,
			wantVersion: "v0.12.3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestHeadersConfig(t, root)
			if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, "go.mod"), []byte("module example.com/test\n\ngo 1.26\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if tc.apYAML != "" {
				if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(root, ".ap", "ap.yaml"), []byte(tc.apYAML), 0644); err != nil {
					t.Fatal(err)
				}
			}

			presubmitsDir := filepath.Join(root, "dev", "ci", "presubmits")
			if err := os.MkdirAll(presubmitsDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := fileutils.WriteFileAtomic(t.Context(), filepath.Join(presubmitsDir, "ap-test"), []byte("#!/usr/bin/env -S ap bash\nap test //...\n"), 0755); err != nil {
				t.Fatal(err)
			}

			r, err := sourcetree.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			scopes := []*tasks.TaskContext{tasks.NewTaskContext(root, root, r)}
			if err := runGithubActionsGenerator(t.Context(), r, root, scopes); err != nil {
				t.Fatalf("runGithubActionsGenerator: %v", err)
			}

			b, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci-presubmits.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			expectedStep := fmt.Sprintf(`      - name: Setup Go
        uses: %s
        with:
          go-version-file: 'go.mod'

      - name: Setup ap
        uses: %s
        with:
          version: %s`, actionSetupGo, tc.wantUses, tc.wantVersion)
			if !strings.Contains(string(b), expectedStep) {
				t.Errorf("workflow missing expected Setup ap step:\nwant:\n%s\ngot:\n%s", expectedStep, string(b))
			}
		})
	}
}
