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

package govulncheck

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
	"gopkg.in/yaml.v3"
)

func TestVersionsYAMLAndConfig(t *testing.T) {
	latest := Latest("")
	if latest == nil || !strings.HasPrefix(latest.Version, "v") {
		t.Fatalf("Latest(%q) = %v, want non-nil version with v prefix", "", latest)
	}

	repoRoot := t.TempDir()
	if got, err := ResolveVersion(repoRoot, repoRoot); err != nil || got != latest.Version {
		t.Fatalf("ResolveVersion without config = (%q, %v), want (%q, nil)", got, err, latest.Version)
	}

	apDir := filepath.Join(repoRoot, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		content string
		want    string
		wantErr bool
	}{
		{content: "govulncheck: \"1.10.0\"\n", want: "v1.10.0"},
		{content: "govulncheck: latest\n", want: latest.Version},
		{content: "unknown: v1.0.0\n", wantErr: true},
	} {
		if err := os.WriteFile(filepath.Join(apDir, "govulncheck.yaml"), []byte(tc.content), 0644); err != nil {
			t.Fatal(err)
		}
		got, err := ResolveVersion(repoRoot, repoRoot)
		if (err != nil) != tc.wantErr {
			t.Fatalf("ResolveVersion(%q) err = %v, wantErr %v", tc.content, err, tc.wantErr)
		}
		if !tc.wantErr && got != tc.want {
			t.Fatalf("ResolveVersion(%q) = %q, want %q", tc.content, got, tc.want)
		}
	}
	if _, err := ensure(t.Context(), "latest", "go1.27.5", "/bin/go"); err == nil {
		t.Fatal("expected ensure to reject unpinned version 'latest'")
	}
}

func TestEnsureForDir_ToolchainKeyedCacheAndRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake go binary is not supported on Windows")
	}

	cacheDir := t.TempDir()
	t.Setenv("AP_CACHE_DIR", cacheDir)

	repoRoot := t.TempDir()
	modA := filepath.Join(repoRoot, "mod-a")
	modB := filepath.Join(repoRoot, "mod-b")
	for dir, goMod := range map[string]string{
		modA: "module example.com/a\n\ngo 1.27.5\n",
		modB: "module example.com/b\n\ngo 1.27.4\n",
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeFakeGo := func(goVersion, attemptsFile, failMode string) string {
		t.Helper()
		binDir := filepath.Join(cacheDir, "tools", "go", goVersion, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatal(err)
		}
		goBinary := filepath.Join(binDir, "go")
		script := fmt.Sprintf(`#!/bin/sh
set -e
count=$(( $(cat %q 2>/dev/null || echo 0) + 1 ))
echo "$count" > %q
if [ %q = "transient" ] && [ "$count" -eq 1 ]; then
  echo "net/http: TLS handshake timeout" >&2
  exit 1
fi
if [ %q = "permanent" ]; then
  echo "unknown revision" >&2
  exit 1
fi
printf '#!/bin/sh\necho %s\n' > "$GOBIN/govulncheck"
chmod 755 "$GOBIN/govulncheck"
`, attemptsFile, attemptsFile, failMode, failMode, goVersion)
		if err := os.WriteFile(goBinary, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		return goBinary
	}

	attemptsA := filepath.Join(t.TempDir(), "attempts-a")
	writeFakeGo("go1.27.5", attemptsA, "transient")
	writeFakeGo("go1.27.4", filepath.Join(t.TempDir(), "attempts-b"), "none")

	installedA, err := EnsureForDir(t.Context(), repoRoot, modA)
	if err != nil {
		t.Fatalf("EnsureForDir(modA) failed: %v", err)
	}
	installedB, err := EnsureForDir(t.Context(), repoRoot, modB)
	if err != nil {
		t.Fatalf("EnsureForDir(modB) failed: %v", err)
	}
	if installedA.Binary == installedB.Binary ||
		!strings.Contains(installedA.Binary, filepath.Join("go1.27.5", "bin", "govulncheck")) ||
		!strings.Contains(installedB.Binary, filepath.Join("go1.27.4", "bin", "govulncheck")) {
		t.Fatalf("unexpected toolchain cache paths: A=%s B=%s", installedA.Binary, installedB.Binary)
	}

	// Second call hits cache (still 2 attempts total: 1 transient failure + 1 success).
	if _, err := EnsureForDir(t.Context(), repoRoot, modA); err != nil {
		t.Fatalf("second EnsureForDir(modA) failed: %v", err)
	}
	if countBytes, err := os.ReadFile(attemptsA); err != nil || strings.TrimSpace(string(countBytes)) != "2" {
		t.Errorf("attemptsA = (%q, %v), want 2", strings.TrimSpace(string(countBytes)), err)
	}

	// Permanent failure must not retry.
	permanentAttempts := filepath.Join(t.TempDir(), "permanent-attempts")
	goBinary := writeFakeGo("go1.27.5", permanentAttempts, "permanent")
	if _, err := ensure(t.Context(), "v99.99.99", "go1.27.5", goBinary); err == nil {
		t.Fatal("expected permanent error for v99.99.99")
	}
	if permanentBytes, err := os.ReadFile(permanentAttempts); err != nil || strings.TrimSpace(string(permanentBytes)) != "1" {
		t.Errorf("permanentAttempts = (%q, %v), want 1", strings.TrimSpace(string(permanentBytes)), err)
	}
}

func TestUpdate_PreservesExistingAndMinGoVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake go binary is not supported on Windows")
	}

	fakeBinDir := t.TempDir()
	fakeGo := `#!/bin/sh
echo "golang.org/x/vuln v1.10.0 v1.11.0 v1.12.0-rc1 v1.12.0"
`
	if err := os.WriteFile(filepath.Join(fakeBinDir, "go"), []byte(fakeGo), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	tempRepo := t.TempDir()
	targetPath := filepath.Join(tempRepo, "ap", "pkg", "tool", "govulncheck", "versions.yaml")
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		t.Fatal(err)
	}
	existingData, err := yaml.Marshal(&versionsData{Govulncheck: []toolversions.Release{
		{Version: "v1.11.0", MinGoVersion: "go1.27.0"},
		{Version: "v1.9.0"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, existingData, 0644); err != nil {
		t.Fatal(err)
	}

	if err := Update(t.Context(), tempRepo); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	got, err := toolversions.ReadFile(targetPath, "govulncheck")
	if err != nil {
		t.Fatalf("reading updated versions.yaml: %v", err)
	}
	want := []toolversions.Release{
		{Version: "v1.12.0"},
		{Version: "v1.11.0", MinGoVersion: "go1.27.0"},
		{Version: "v1.9.0"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d releases, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].Version != want[i].Version || got[i].MinGoVersion != want[i].MinGoVersion {
			t.Errorf("got[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
