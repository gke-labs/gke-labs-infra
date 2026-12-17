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

package spec

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
	"gopkg.in/yaml.v3"
)

func TestFetchText(t *testing.T) {
	var count503 atomic.Int32
	var count404 atomic.Int32
	var countCancelled atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/retry-then-succeed":
			if count503.Add(1) == 1 {
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte("v1.2.3\n"))
		case "/notfound":
			count404.Add(1)
			http.Error(w, "not found", http.StatusNotFound)
		case "/cancelled":
			countCancelled.Add(1)
			_, _ = w.Write([]byte("unexpected"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	tests := []struct {
		name       string
		path       string
		makeCtx    func(t *testing.T) context.Context
		want       string
		wantErrSub string
		wantCount  int32
		getCount   func() int32
	}{
		{
			name: "succeeds after a 503 then 200",
			path: "/retry-then-succeed",
			makeCtx: func(t *testing.T) context.Context {
				return t.Context()
			},
			want:      "v1.2.3",
			wantCount: 2,
			getCount:  count503.Load,
		},
		{
			name: "does not retry a 404",
			path: "/notfound",
			makeCtx: func(t *testing.T) context.Context {
				return t.Context()
			},
			wantErrSub: "HTTP 404",
			wantCount:  1,
			getCount:   count404.Load,
		},
		{
			name: "returns promptly when the caller's context is already cancelled",
			path: "/cancelled",
			makeCtx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx
			},
			wantErrSub: "context canceled",
			wantCount:  0,
			getCount:   countCancelled.Load,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.makeCtx(t)
			start := time.Now()
			got, err := fetchText(ctx, server.URL+tc.path)
			elapsed := time.Since(start)

			if tc.wantErrSub != "" {
				if err == nil {
					t.Fatalf("fetchText() expected error containing %q, got nil", tc.wantErrSub)
				}
				if !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Errorf("fetchText() error = %v, want substring %q", err, tc.wantErrSub)
				}
			} else {
				if err != nil {
					t.Fatalf("fetchText() unexpected error: %v", err)
				}
				if got != tc.want {
					t.Errorf("fetchText() = %q, want %q", got, tc.want)
				}
			}

			if tc.getCount != nil {
				if gotCount := tc.getCount(); gotCount != tc.wantCount {
					t.Errorf("request count = %d, want %d", gotCount, tc.wantCount)
				}
			}

			if tc.name == "returns promptly when the caller's context is already cancelled" {
				if elapsed > 100*time.Millisecond {
					t.Errorf("cancelled context took too long to return: %v", elapsed)
				}
			}
		})
	}
}

type fakeSource struct{ versions []string }

func (f *fakeSource) Versions(context.Context) ([]string, error) { return f.versions, nil }
func (f *fakeSource) AssetURL(tag, goos, goarch string) string   { return tag }
func (f *fakeSource) Digest(_ context.Context, tag, _, _ string) (string, error) {
	return "sha256:" + tag, nil
}

func TestUpdate_PreservesExistingVersions(t *testing.T) {
	tempRepo := t.TempDir()
	targetPath := filepath.Join(tempRepo, "ap", "pkg", "tool", "demo", "versions.yaml")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		t.Fatal(err)
	}
	existingData, err := yaml.Marshal(map[string][]toolversions.Release{"demo": {
		{Version: "v1.2.0", MinGoVersion: "go1.27.5", Assets: map[string]string{"linux-amd64": "sha256:stale"}},
		{Version: "v1.0.0", MinGoVersion: "go1.26.0", Assets: map[string]string{"linux-amd64": "sha256:older"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, existingData, 0644); err != nil {
		t.Fatal(err)
	}

	testSpec := &Spec{
		Name:      "demo",
		Platforms: []string{"linux-amd64"},
		Source:    &fakeSource{versions: []string{"v1.6.0", "v1.5.0", "v1.4.0", "v1.3.0", "v1.2.0", "v1.1.0"}},
	}
	if err := Update(t.Context(), testSpec, tempRepo); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := toolversions.ReadFile(targetPath, "demo")
	if err != nil {
		t.Fatalf("reading updated versions.yaml: %v", err)
	}
	want := []string{"v1.6.0", "v1.5.0", "v1.4.0", "v1.3.0", "v1.2.0", "v1.0.0"}
	if len(got) != len(want) {
		t.Fatalf("got %d releases, want %d: %v", len(got), len(want), got)
	}
	for i, wantVersion := range want {
		if got[i].Version != wantVersion {
			t.Errorf("got[%d].Version = %q, want %q", i, got[i].Version, wantVersion)
		}
	}
	if got[4].Assets["linux-amd64"] != "sha256:v1.2.0" || got[5].Assets["linux-amd64"] != "sha256:older" {
		t.Errorf("unexpected digests: v1.2.0=%q v1.0.0=%q", got[4].Assets["linux-amd64"], got[5].Assets["linux-amd64"])
	}
	if got[4].MinGoVersion != "go1.27.5" || got[5].MinGoVersion != "go1.26.0" {
		t.Errorf("unexpected MinGoVersion: v1.2.0=%q v1.0.0=%q", got[4].MinGoVersion, got[5].MinGoVersion)
	}
}

func TestGoVersionGatedDefault(t *testing.T) {
	gatedSpec := &Spec{
		Name:         "demo",
		VersionsYAML: []byte("demo:\n  - version: v2.0.0\n    minGoVersion: go1.27.5\n    assets:\n      linux-amd64: sha256:2222\n  - version: v1.0.0\n    assets:\n      linux-amd64: sha256:1111\n"),
	}

	cacheDirectory := t.TempDir()
	t.Setenv("AP_CACHE_DIR", cacheDirectory)
	for _, version := range []string{"v1.0.0", "v2.0.0"} {
		binaryPath := filepath.Join(cacheDirectory, "tools", "demo", version, "bin", gatedSpec.BinaryName())
		if err := os.MkdirAll(filepath.Dir(binaryPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binaryPath, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ name, goMod, toolYAML, wantVersion string }{
		{"older go ignores toolchain", "module m\n\ngo 1.27.4\n\ntoolchain go1.27.5\n", "", "v1.0.0"},
		{"matching go selects gated", "module m\n\ngo 1.27.5\n", "", "v2.0.0"},
		{"latest respects gate", "module m\n\ngo 1.27.4\n", "demo: latest\n", "v1.0.0"},
		{"explicit pin bypasses gate", "module m\n\ngo 1.27.4\n", "demo: v2.0.0\n", "v2.0.0"},
		{"outside go module", "", "", "v1.0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			if tc.goMod != "" {
				if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte(tc.goMod), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.toolYAML != "" {
				if err := os.MkdirAll(filepath.Join(repo, ".ap"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(repo, ".ap", "demo.yaml"), []byte(tc.toolYAML), 0644); err != nil {
					t.Fatal(err)
				}
			}
			gotBinary, err := EnsureForRepo(t.Context(), gatedSpec, repo)
			if err != nil {
				t.Fatalf("EnsureForRepo failed: %v", err)
			}
			wantBinary := filepath.Join(cacheDirectory, "tools", "demo", tc.wantVersion, "bin", gatedSpec.BinaryName())
			if gotBinary != wantBinary {
				t.Errorf("EnsureForRepo() = %q, want %q", gotBinary, wantBinary)
			}
		})
	}
}
