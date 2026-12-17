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

package versions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse_Success(t *testing.T) {
	data := []byte(`
tools:
  - version: "2.0.0"
    assets:
      linux-amd64: sha256:1111111111111111111111111111111111111111111111111111111111111111
  - version: "1.0.0"
    assets:
      linux-amd64: sha256:2222222222222222222222222222222222222222222222222222222222222222
`)

	rels, err := Parse(data, "tools")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rels) != 2 {
		t.Fatalf("expected 2 releases, got %d", len(rels))
	}

	latest := Latest(rels, "")
	if latest == nil || latest.Version != "2.0.0" {
		t.Fatalf("expected latest version 2.0.0, got %v", latest)
	}

	found, ok := Lookup(rels, "1.0.0")
	if !ok || found.Version != "1.0.0" {
		t.Errorf("expected to find 1.0.0, got %v", found)
	}

	foundV, okV := Lookup(rels, "v1.0.0")
	if !okV || foundV.Version != "1.0.0" {
		t.Errorf("expected to find v1.0.0, got %v", foundV)
	}

	foundGo, okGo := Lookup(rels, "go1.0.0")
	if !okGo || foundGo.Version != "1.0.0" {
		t.Errorf("expected to find go1.0.0, got %v", foundGo)
	}

	_, okNone := Lookup(rels, "9.9.9")
	if okNone {
		t.Error("expected Lookup to return false for nonexistent version")
	}
}

func TestParse_MissingSection(t *testing.T) {
	data := []byte(`
other:
  - version: "1.0.0"
`)

	_, err := Parse(data, "tools")
	if err == nil {
		t.Fatal("expected error for missing section, got nil")
	}
}

func TestParse_StrictRejectsUnknownFields(t *testing.T) {
	data := []byte(`
tools:
  - version: "1.0.0"
    unknown_field: "bad"
    assets:
      linux-amd64: sha256:1111111111111111111111111111111111111111111111111111111111111111
`)

	_, err := Parse(data, "tools")
	if err == nil {
		t.Fatal("expected strict unmarshal to reject unknown_field, got nil")
	}
}

func TestLatest_Empty(t *testing.T) {
	if got := Latest(nil, ""); got != nil {
		t.Errorf("expected nil for empty slice, got %v", got)
	}
}

func TestParse_MinGoVersion(t *testing.T) {
	valid := []byte("tools:\n  - version: \"2.0.0\"\n    minGoVersion: \"go1.27.5\"\n")
	rels, err := Parse(valid, "tools")
	if err != nil {
		t.Fatalf("unexpected error for valid minGoVersion: %v", err)
	}
	if rels[0].MinGoVersion != "go1.27.5" {
		t.Errorf("got MinGoVersion %q, want go1.27.5", rels[0].MinGoVersion)
	}
	for _, bad := range []string{"1.27.5", "go1.27.5.1", "not-a-version"} {
		data := []byte("tools:\n  - version: \"2.0.0\"\n    minGoVersion: \"" + bad + "\"\n")
		if _, err := Parse(data, "tools"); err == nil {
			t.Errorf("Parse accepted invalid minGoVersion %q", bad)
		}
	}
}

func TestLatest_MinGoVersion(t *testing.T) {
	releases := []Release{
		{Version: "3.0.0", MinGoVersion: "go1.28"},
		{Version: "2.0.0", MinGoVersion: "go1.27.5"},
		{Version: "1.0.0"},
	}
	for _, tc := range []struct{ goVersion, want string }{
		{"", "1.0.0"},
		{"invalid", "1.0.0"},
		{"1.27.4", "1.0.0"},
		{"1.27.5", "2.0.0"},
		{"go1.27.5", "2.0.0"},
		{"1.27.6", "2.0.0"},
		{"1.28.0", "3.0.0"},
	} {
		if got := Latest(releases, tc.goVersion); got == nil || got.Version != tc.want {
			t.Errorf("Latest(releases, %q) = %v, want %q", tc.goVersion, got, tc.want)
		}
	}

	allGated := []Release{{Version: "2.0.0", MinGoVersion: "go1.28"}, {Version: "1.0.0", MinGoVersion: "go1.27.5"}}
	for _, goVersion := range []string{"", "1.26.0"} {
		if got := Latest(allGated, goVersion); got == nil || got.Version != "1.0.0" {
			t.Errorf("Latest(allGated, %q) = %v, want fallback 1.0.0", goVersion, got)
		}
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"29.9.2", "29.8.2", 1},
		{"29.8.2", "29.9.2", -1},
		{"29.9.2", "29.9.2", 0},
		{"v29.9.2", "29.9.2", 0},
		{"0.38.1", "0.21.1", 1},
		{"36.2", "36.1", 1},
		{"1.0.0", "1.0", 0},
		{"1.2.3-rc1", "1.2.3", 0},
		{"go1.27.3", "go1.27.2", 1},
		{"go1.27.2", "go1.27.3", -1},
		{"go1.27.3", "1.27.3", 0},
		{"go1.26.10", "go1.27.0", -1},
	}
	for _, tc := range tests {
		got := Compare(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSortNewestFirst(t *testing.T) {
	rels := []Release{
		{Version: "28.0.1"},
		{Version: "29.9.2"},
		{Version: "29.8.2"},
	}
	SortNewestFirst(rels)
	if rels[0].Version != "29.9.2" || rels[1].Version != "29.8.2" || rels[2].Version != "28.0.1" {
		t.Errorf("unexpected sort order: %v", rels)
	}
}

func TestMerge(t *testing.T) {
	existing := []Release{
		{Version: "v1.1.0", MinGoVersion: "go1.27.5", Assets: map[string]string{"linux-amd64": "sha256:old"}},
		{Version: "v1.0.0", MinGoVersion: "go1.26.0", Assets: map[string]string{"linux-amd64": "sha256:kept"}},
	}
	incoming := []Release{
		{Version: "1.1.0", Assets: map[string]string{"linux-amd64": "sha256:refreshed"}},
		{Version: "v1.2.0", Assets: map[string]string{"linux-amd64": "sha256:new"}},
	}

	got := Merge(existing, incoming)
	wantVersions := []string{"v1.2.0", "1.1.0", "v1.0.0"}
	if len(got) != len(wantVersions) {
		t.Fatalf("Merge returned %d releases, want %d: %v", len(got), len(wantVersions), got)
	}
	for i, want := range wantVersions {
		if got[i].Version != want {
			t.Errorf("got[%d].Version = %q, want %q", i, got[i].Version, want)
		}
	}
	if got[1].Assets["linux-amd64"] != "sha256:refreshed" {
		t.Errorf("expected incoming digest to refresh existing entry, got %q", got[1].Assets["linux-amd64"])
	}
	if got[1].MinGoVersion != "go1.27.5" {
		t.Errorf("expected refreshed entry to preserve MinGoVersion go1.27.5, got %q", got[1].MinGoVersion)
	}
	if got[2].Assets["linux-amd64"] != "sha256:kept" {
		t.Errorf("expected older entry digest to be preserved, got %q", got[2].Assets["linux-amd64"])
	}
	if got[2].MinGoVersion != "go1.26.0" {
		t.Errorf("expected older entry to preserve MinGoVersion go1.26.0, got %q", got[2].MinGoVersion)
	}
}

func TestReadFile(t *testing.T) {
	missing, err := ReadFile(filepath.Join(t.TempDir(), "missing.yaml"), "tools")
	if err != nil {
		t.Fatalf("ReadFile missing file returned error: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("ReadFile missing file returned %v, want empty", missing)
	}

	badPath := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(badPath, []byte("tools: [invalid\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(badPath, "tools"); err == nil {
		t.Fatal("expected error reading invalid YAML, got nil")
	}
}
