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

package tool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputeCacheKey_AllToolsHaveResolveVersion(t *testing.T) {
	for _, registeredTool := range All() {
		if registeredTool.Name == fakeSymlinkToolName {
			continue
		}
		if registeredTool.ResolveVersion == nil {
			t.Errorf("registered tool %q is missing ResolveVersion", registeredTool.Name)
		}
	}
}

func TestComputeCacheKey_InvalidationAndStability(t *testing.T) {
	cacheDirectory := t.TempDir()
	t.Setenv("AP_CACHE_DIR", cacheDirectory)

	repoRoot := t.TempDir()
	writeFile := func(relativePath, content string) {
		t.Helper()
		fullPath := filepath.Join(repoRoot, relativePath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	compute := func(goarch string) CacheKeyResult {
		t.Helper()
		result, err := ComputeCacheKey(CacheKeyOptions{
			RepoRoot: repoRoot,
			Job:      "ap-lint",
			GOOS:     "linux",
			GOARCH:   goarch,
		})
		if err != nil {
			t.Fatalf("ComputeCacheKey(%s): %v", goarch, err)
		}
		return result
	}

	writeFile("sub/go.mod", `module example.com/sub

go 1.26

require example.com/a v1.0.0
`)
	writeFile(".ap/proto.yaml", `protoc: "36.2"
plugins:
  protoc-gen-go: "v1.36.12"
`)

	base := compute("amd64")
	if wantPath := filepath.Join(cacheDirectory, "tools"); base.Path != wantPath {
		t.Errorf("Path = %q, want %q", base.Path, wantPath)
	}
	wantRestoreKey := "ap-tools-ap-lint-linux-amd64-"
	if base.RestoreKey != wantRestoreKey || !strings.HasPrefix(base.Key, wantRestoreKey) || len(base.Key) <= len(wantRestoreKey) {
		t.Errorf("unexpected keys: %+v", base)
	}

	// Unrelated go.mod require edits and non-tool .ap files must not invalidate the key.
	writeFile("sub/go.mod", `module example.com/sub

go 1.26

require (
	example.com/a v1.1.0
	example.com/b/v2 v2.0.0
)
`)
	writeFile(".ap/headers.yaml", "license: apache-2.0\n")
	if got := compute("amd64"); got.Key != base.Key {
		t.Errorf("unrelated edits changed key: got %q, want %q", got.Key, base.Key)
	}

	// Runner architecture change must invalidate both key and restore-key.
	if arm64 := compute("arm64"); arm64.Key == base.Key || arm64.RestoreKey == base.RestoreKey {
		t.Errorf("arch change did not invalidate keys: %+v vs %+v", arm64, base)
	}

	// Tool version change in .ap/proto.yaml must invalidate the key.
	writeFile(".ap/proto.yaml", `protoc: "36.2"
plugins:
  protoc-gen-go: "v1.36.13"
`)
	afterToolChange := compute("amd64")
	if afterToolChange.Key == base.Key {
		t.Errorf("tool version change did not invalidate key (%q)", afterToolChange.Key)
	}

	// Sub-module go directive change (even with no root go.mod) must invalidate the key.
	writeFile("sub/go.mod", `module example.com/sub

go 1.27

require example.com/a v1.1.0
`)
	if afterGoBump := compute("amd64"); afterGoBump.Key == afterToolChange.Key {
		t.Errorf("sub-module go directive change did not invalidate key (%q)", afterGoBump.Key)
	}
}
