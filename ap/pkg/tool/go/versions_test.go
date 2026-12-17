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

package gotool

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
	"gopkg.in/yaml.v3"
)

func TestVersionsYAML_Structure(t *testing.T) {
	if len(parsedGoReleases) == 0 {
		t.Fatal("no Go releases parsed from versions.yaml")
	}
	if len(parsedGoReleases) < 5 {
		t.Fatalf("expected at least 5 releases in versions.yaml, got %d", len(parsedGoReleases))
	}

	for _, rel := range parsedGoReleases {
		if rel.Version == "" {
			t.Errorf("empty Go version in release")
		}
		if len(rel.Assets) != 5 {
			t.Errorf("Go release %s has %d assets, want 5", rel.Version, len(rel.Assets))
		}
		for _, plat := range supportedPlatforms {
			digest, ok := rel.Assets[plat]
			if !ok || digest == "" {
				t.Errorf("Go release %s missing asset for platform %s", rel.Version, plat)
				continue
			}
			if !strings.HasPrefix(digest, "sha256:") {
				t.Errorf("Go release %s asset %s digest does not have sha256: prefix: %s", rel.Version, plat, digest)
			}
			if len(digest) != len("sha256:")+64 {
				t.Errorf("Go release %s asset %s digest length is invalid: %s", rel.Version, plat, digest)
			}
		}
	}
}

func TestLookupGo(t *testing.T) {
	rel, ok := LookupGo("go1.27.3")
	if !ok || rel == nil {
		t.Fatal("expected to find go1.27.3")
	}
	if rel.Version != "go1.27.3" {
		t.Errorf("expected version go1.27.3, got %s", rel.Version)
	}

	relNoPrefix, okNoPrefix := LookupGo("1.27.3")
	if !okNoPrefix || relNoPrefix == nil {
		t.Fatal("expected to find 1.27.3")
	}

	relV, okV := LookupGo("v1.27.3")
	if !okV || relV == nil {
		t.Fatal("expected to find v1.27.3")
	}

	_, okNone := LookupGo("go0.0.0-nonexistent")
	if okNone {
		t.Error("expected LookupGo for nonexistent version to return false")
	}
}

func TestVersionsYAML_Sorted(t *testing.T) {
	var prev string
	for i, rel := range parsedGoReleases {
		if i > 0 {
			curr := rel.Version
			if toolversions.Compare(prev, curr) <= 0 {
				t.Errorf("Go versions table is not sorted newest-first: %s is not newer than %s", prev, curr)
			}
		}
		prev = rel.Version
	}
}

// TestNoGoGenerateDirective verifies that no //go:generate directive exists under
// ap/pkg/tool/go so that ap generate does not automatically run update-versions in CI.
func TestNoGoGenerateDirective(t *testing.T) {
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(info.Name(), ".go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for lineNum, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//go:generate") {
				t.Errorf("%s:%d has //go:generate directive: %s", path, lineNum+1, trimmed)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed walking directory: %v", err)
	}
}

func TestUpdate_PreservesExistingVersions(t *testing.T) {
	tempRepo := t.TempDir()
	targetPath := filepath.Join(tempRepo, "ap", "pkg", "tool", "go", "versions.yaml")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		t.Fatal(err)
	}
	existingData, err := yaml.Marshal(&versionsData{Go: []toolversions.Release{
		{Version: "go1.27.2", Assets: map[string]string{"linux-amd64": "sha256:stale"}},
		{Version: "go1.27.0", Assets: map[string]string{"linux-amd64": "sha256:older"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, existingData, 0644); err != nil {
		t.Fatal(err)
	}

	var upstream []dlRelease
	for _, version := range []string{"go1.27.6", "go1.27.5", "go1.27.4", "go1.27.3", "go1.27.2", "go1.27.1"} {
		var files []dlFile
		for _, platform := range supportedPlatforms {
			goos, goarch, _ := strings.Cut(platform, "-")
			files = append(files, dlFile{OS: goos, Arch: goarch, SHA256: version, Kind: "archive"})
		}
		upstream = append(upstream, dlRelease{Version: version, Stable: true, Files: files})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(upstream)
	}))
	defer server.Close()

	t.Setenv("GO_DEV_DL_URL", server.URL)
	if err := Update(scoped.WithHTTPClient(t.Context(), server.Client()), tempRepo); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := toolversions.ReadFile(targetPath, "go")
	if err != nil {
		t.Fatalf("reading updated versions.yaml: %v", err)
	}
	want := []string{"go1.27.6", "go1.27.5", "go1.27.4", "go1.27.3", "go1.27.2", "go1.27.0"}
	if len(got) != len(want) {
		t.Fatalf("got %d releases, want %d: %v", len(got), len(want), got)
	}
	for i, wantVersion := range want {
		if got[i].Version != wantVersion {
			t.Errorf("got[%d].Version = %q, want %q", i, got[i].Version, wantVersion)
		}
	}
	if got[4].Assets["linux-amd64"] != "sha256:go1.27.2" || got[5].Assets["linux-amd64"] != "sha256:older" {
		t.Errorf("unexpected digests: go1.27.2=%q go1.27.0=%q", got[4].Assets["linux-amd64"], got[5].Assets["linux-amd64"])
	}
}

func TestNearestGoVersion(t *testing.T) {
	root := t.TempDir()
	if got, err := NearestGoVersion(root); err != nil || got != "" {
		t.Fatalf("outside module: NearestGoVersion = (%q, %v), want (\"\", nil)", got, err)
	}

	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/root\n\ngo 1.27.4\n\ntoolchain go1.27.5\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got, err := NearestGoVersion(root); err != nil || got != "1.27.4" {
		t.Fatalf("root go.mod: NearestGoVersion = (%q, %v), want (\"1.27.4\", nil)", got, err)
	}

	sub := filepath.Join(root, "sub", "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "go.mod"), []byte("module example.com/sub\n\ngo 1.26.2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if got, err := NearestGoVersion(root); err != nil || got != "1.26.2" {
		t.Fatalf("nested go.mod: NearestGoVersion = (%q, %v), want (\"1.26.2\", nil)", got, err)
	}

	nestedNonGo := filepath.Join(root, "non-go")
	if err := os.MkdirAll(nestedNonGo, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nestedNonGo)
	if got, err := NearestGoVersion(nestedNonGo); err != nil || got != "" {
		t.Fatalf("nested repo without go.mod: NearestGoVersion = (%q, %v), want (\"\", nil)", got, err)
	}
	if got, err := NearestGoVersion(""); err != nil || got != "1.27.4" {
		t.Fatalf("unbounded search: NearestGoVersion(\"\") = (%q, %v), want (\"1.27.4\", nil)", got, err)
	}
}
