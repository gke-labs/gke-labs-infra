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

package protoc

import (
	"encoding/json"
	"fmt"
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

// TestVersionsTableIntegrity asserts every table entry has digests for all supported assets
// and that the table is sorted newest first.
func TestVersionsTableIntegrity(t *testing.T) {
	if len(parsedVersions.Protoc) == 0 {
		t.Fatal("expected at least one protoc release in versions table")
	}

	for i, rel := range parsedVersions.Protoc {
		if rel.Version == "" {
			t.Errorf("entry %d has empty version", i)
		}

		for _, plat := range supportedPlatforms {
			expectedAsset := fmt.Sprintf("protoc-%s-%s.zip", rel.Version, plat)
			digest, ok := rel.Assets[expectedAsset]
			if !ok || digest == "" {
				t.Errorf("entry %s missing asset %s or has empty digest", rel.Version, expectedAsset)
			}
			if !strings.HasPrefix(digest, "sha256:") {
				t.Errorf("entry %s asset %s digest does not have sha256: prefix: %s", rel.Version, expectedAsset, digest)
			}
		}

		if i > 0 {
			prev := parsedVersions.Protoc[i-1].Version
			curr := rel.Version
			if toolversions.Compare(prev, curr) <= 0 {
				t.Errorf("versions table is not sorted newest-first: %s is not newer than %s", prev, curr)
			}
		}
	}

	for _, plugin := range []string{"protoc-gen-go", "protoc-gen-go-grpc"} {
		ver, ok := PluginVersion(plugin, "")
		if !ok || ver == "" {
			t.Errorf("missing version for plugin %s", plugin)
		}
		releases := parsedVersions.Plugins[plugin]
		for i, release := range releases {
			if release.Version == "" {
				t.Errorf("plugin %s entry %d has empty version", plugin, i)
			}
			if i > 0 && toolversions.Compare(releases[i-1].Version, release.Version) <= 0 {
				t.Errorf("plugin %s table is not sorted newest-first: %s is not newer than %s", plugin, releases[i-1].Version, release.Version)
			}
		}
	}
}

func TestParsePlugins_MinGoVersion(t *testing.T) {
	valid := []byte("plugins:\n  protoc-gen-go:\n    - version: v1.37.0\n      minGoVersion: go1.27.5\n    - version: v1.36.12\n")
	plugins, err := parsePlugins(valid)
	if err != nil {
		t.Fatalf("parsePlugins(valid) failed: %v", err)
	}
	table := versionsData{Plugins: plugins}
	if got, ok := table.pluginVersion("go", "1.27.4"); !ok || got != "v1.36.12" {
		t.Errorf("pluginVersion(go, 1.27.4) = (%q, %v), want (v1.36.12, true)", got, ok)
	}
	if got, ok := table.pluginVersion("protoc-gen-go", "go1.27.5"); !ok || got != "v1.37.0" {
		t.Errorf("pluginVersion(protoc-gen-go, go1.27.5) = (%q, %v), want (v1.37.0, true)", got, ok)
	}
	if _, ok := table.pluginVersion("protoc-gen-unknown", "1.27.5"); ok {
		t.Error("expected unknown plugin to return ok=false")
	}

	for _, bad := range []string{
		"plugins:\n  protoc-gen-go:\n    - version: v1.37.0\n      minGoVersion: 1.27.5\n",
		"plugins:\n  protoc-gen-go:\n    - version: v1.37.0\n      unknownField: true\n",
	} {
		if _, err := parsePlugins([]byte(bad)); err == nil {
			t.Errorf("parsePlugins accepted invalid YAML: %s", bad)
		}
	}
}

// TestUpdateVersionsFile tests that update-versions rewrites versions.yaml against a mock GitHub API
// and follows Link headers across multiple pages.
func TestUpdateVersionsFile(t *testing.T) {
	page1Releases := []githubRelease{
		{
			TagName: "v37.0",
			Assets: []githubAsset{
				{Name: "protoc-37.0-linux-x86_64.zip", Digest: "sha256:1111111111111111111111111111111111111111111111111111111111111111"},
				{Name: "protoc-37.0-linux-aarch_64.zip", Digest: "sha256:2222222222222222222222222222222222222222222222222222222222222222"},
				{Name: "protoc-37.0-osx-x86_64.zip", Digest: "sha256:3333333333333333333333333333333333333333333333333333333333333333"},
				{Name: "protoc-37.0-osx-aarch_64.zip", Digest: "sha256:4444444444444444444444444444444444444444444444444444444444444444"},
				{Name: "protoc-37.0-win64.zip", Digest: "sha256:5555555555555555555555555555555555555555555555555555555555555555"},
			},
		},
	}
	page2Releases := []githubRelease{
		{
			TagName: "v36.9",
			Assets: []githubAsset{
				{Name: "protoc-36.9-linux-x86_64.zip", Digest: "sha256:6666666666666666666666666666666666666666666666666666666666666666"},
				{Name: "protoc-36.9-linux-aarch_64.zip", Digest: "sha256:7777777777777777777777777777777777777777777777777777777777777777"},
				{Name: "protoc-36.9-osx-x86_64.zip", Digest: "sha256:8888888888888888888888888888888888888888888888888888888888888888"},
				{Name: "protoc-36.9-osx-aarch_64.zip", Digest: "sha256:9999999999999999999999999999999999999999999999999999999999999999"},
				{Name: "protoc-36.9-win64.zip", Digest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			},
		},
	}

	var page1Requested, page2Requested bool
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			page2Requested = true
			_ = json.NewEncoder(w).Encode(page2Releases)
			return
		}
		page1Requested = true
		w.Header().Set("Link", fmt.Sprintf("<%s/repos/protocolbuffers/protobuf/releases?per_page=100&page=2>; rel=\"next\"", server.URL))
		_ = json.NewEncoder(w).Encode(page1Releases)
	}))
	defer server.Close()

	t.Setenv("PROTOC_GITHUB_API_BASE_URL", server.URL)

	tempRepo := t.TempDir()
	yamlDir := filepath.Join(tempRepo, "ap", "pkg", "tool", "protoc")
	if err := os.MkdirAll(yamlDir, 0755); err != nil {
		t.Fatal(err)
	}

	ctx := scoped.WithHTTPClient(t.Context(), server.Client())
	err := UpdateVersionsFile(ctx, tempRepo)
	if err != nil {
		t.Fatalf("UpdateVersionsFile failed: %v", err)
	}

	if !page1Requested {
		t.Errorf("expected page 1 to be requested")
	}
	if !page2Requested {
		t.Errorf("expected page 2 to be requested via Link header")
	}

	written, err := os.ReadFile(filepath.Join(yamlDir, "versions.yaml"))
	if err != nil {
		t.Fatalf("failed to read written versions.yaml: %v", err)
	}

	var parsed versionsData
	if err := yaml.Unmarshal(written, &parsed); err != nil {
		t.Fatalf("failed to parse rewritten versions.yaml: %v", err)
	}

	if len(parsed.Protoc) != 2 {
		t.Fatalf("expected 2 protoc releases across both pages, got: %d", len(parsed.Protoc))
	}
	if parsed.Protoc[0].Version != "37.0" {
		t.Errorf("expected parsed.Protoc[0].Version to be 37.0, got: %s", parsed.Protoc[0].Version)
	}
	if parsed.Protoc[1].Version != "36.9" {
		t.Errorf("expected parsed.Protoc[1].Version to be 36.9, got: %s", parsed.Protoc[1].Version)
	}
	if len(parsed.Plugins["protoc-gen-go"]) != 1 || parsed.Plugins["protoc-gen-go"][0].Version == "" {
		t.Fatalf("expected 1 protoc-gen-go plugin version, got: %v", parsed.Plugins["protoc-gen-go"])
	}

	// Verify re-running update-versions merges new versions while preserving older and gated entries.
	latestGoPlugin := parsed.Plugins["protoc-gen-go"][0].Version
	latestGRPCPlugin := parsed.Plugins["protoc-gen-go-grpc"][0].Version
	parsed.Plugins["protoc-gen-go"] = []toolversions.Release{
		{Version: latestGoPlugin, MinGoVersion: "go1.27.5"},
		{Version: "v1.35.0"},
	}
	parsed.Plugins["protoc-gen-go-grpc"] = []toolversions.Release{
		{Version: "v1.0.0", MinGoVersion: "go1.26.0"},
	}
	seeded, err := yaml.Marshal(&parsed)
	if err != nil {
		t.Fatalf("failed to marshal seeded versions.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(yamlDir, "versions.yaml"), seeded, 0644); err != nil {
		t.Fatalf("failed to write seeded versions.yaml: %v", err)
	}

	if err := UpdateVersionsFile(ctx, tempRepo); err != nil {
		t.Fatalf("second UpdateVersionsFile failed: %v", err)
	}
	rewritten, err := os.ReadFile(filepath.Join(yamlDir, "versions.yaml"))
	if err != nil {
		t.Fatalf("failed to read rewritten versions.yaml: %v", err)
	}
	mergedPlugins, err := parsePlugins(rewritten)
	if err != nil {
		t.Fatalf("failed to parse rewritten plugins: %v", err)
	}
	gotGoPlugins := mergedPlugins["protoc-gen-go"]
	if len(gotGoPlugins) != 2 || gotGoPlugins[0].Version != latestGoPlugin || gotGoPlugins[0].MinGoVersion != "go1.27.5" || gotGoPlugins[1].Version != "v1.35.0" {
		t.Errorf("unexpected merged protoc-gen-go releases: %+v", gotGoPlugins)
	}
	gotGRPCPlugins := mergedPlugins["protoc-gen-go-grpc"]
	if len(gotGRPCPlugins) != 2 || gotGRPCPlugins[0].Version != latestGRPCPlugin || gotGRPCPlugins[1].Version != "v1.0.0" || gotGRPCPlugins[1].MinGoVersion != "go1.26.0" {
		t.Errorf("unexpected merged protoc-gen-go-grpc releases: %+v", gotGRPCPlugins)
	}
}

// TestNoGoGenerateDirective verifies that no //go:generate directive exists under
// ap/pkg/tool/protoc so that ap generate does not automatically run update-versions in CI.
func TestNoGoGenerateDirective(t *testing.T) {
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(info.Name(), ".go") {
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		lines := strings.Split(string(content), "\n")
		for lineNum, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//go:generate") {
				t.Errorf("%s:%d contains unexpected //go:generate directive: %s (update-versions must only be run manually or by scheduled jobs, never on every ap generate / CI run)", path, lineNum+1, trimmed)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed to walk package directory: %v", err)
	}
}
