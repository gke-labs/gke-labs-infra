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
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
)

func TestResolveProtocAsset(t *testing.T) {
	tests := []struct {
		version string
		goos    string
		goarch  string
		want    string
		wantErr bool
	}{
		{"36.2", "linux", "amd64", "protoc-36.2-linux-x86_64.zip", false},
		{"v36.2", "linux", "arm64", "protoc-36.2-linux-aarch_64.zip", false},
		{"36.2", "darwin", "amd64", "protoc-36.2-osx-x86_64.zip", false},
		{"36.2", "darwin", "arm64", "protoc-36.2-osx-aarch_64.zip", false},
		{"36.2", "windows", "amd64", "protoc-36.2-win64.zip", false},
		{"36.2", "unknown", "amd64", "", true},
		{"36.2", "linux", "unknown", "", true},
	}

	for _, tt := range tests {
		got, err := ResolveProtocAsset(tt.version, tt.goos, tt.goarch)
		if (err != nil) != tt.wantErr {
			t.Errorf("ResolveProtocAsset(%s, %s, %s) error = %v, wantErr %v", tt.version, tt.goos, tt.goarch, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("ResolveProtocAsset(%s, %s, %s) = %s, want %s", tt.version, tt.goos, tt.goarch, got, tt.want)
		}
	}
}

type failTransport struct{}

func (f *failTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("network is disabled: %s", req.URL)
}

func TestEnsureProtoc_Resolution(t *testing.T) {
	ctx := scoped.WithHTTPClient(t.Context(), &http.Client{Transport: &failTransport{}})

	// 1. "latest" resolves to the newest table entry with no network
	wantLatest := Latest("").Version
	ver, downloadURL, digest, err := resolveProtocRelease(ctx, "latest")
	if err != nil {
		t.Fatalf("resolveProtocRelease(latest) failed: %v", err)
	}
	if ver != wantLatest {
		t.Errorf("expected version %s, got %s", wantLatest, ver)
	}
	if !strings.Contains(downloadURL, wantLatest) {
		t.Errorf("expected download URL to contain %s, got %s", wantLatest, downloadURL)
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Errorf("expected digest with sha256: prefix, got %s", digest)
	}

	// 2. Listed version (35.1) resolves to table entry with no network
	ver, downloadURL, digest, err = resolveProtocRelease(ctx, "35.1")
	if err != nil {
		t.Fatalf("resolveProtocRelease(35.1) failed: %v", err)
	}
	if ver != "35.1" {
		t.Errorf("expected version 35.1, got %s", ver)
	}
	if !strings.Contains(downloadURL, "35.1") {
		t.Errorf("expected download URL to contain 35.1, got %s", downloadURL)
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Errorf("expected digest with sha256: prefix, got %s", digest)
	}

	// 3. Unlisted version (24.4) warns and falls back to GitHub API (which fails via failing client)
	var logBuf bytes.Buffer
	testCtx := scoped.WithLog(ctx, scoped.NewLogger(slog.NewTextHandler(&logBuf, nil)))

	_, _, _, err = resolveProtocRelease(testCtx, "24.4")
	if err == nil {
		t.Fatal("expected error from failed network request on unlisted version, got nil")
	}
	if !strings.Contains(err.Error(), "network is disabled") {
		t.Errorf("expected error to mention disabled network, got: %v", err)
	}

	wantWarn := "protoc is not in versions.yaml; resolving it from the GitHub API, which is rate limited; run 'ap tool update-versions' to add it"
	if !strings.Contains(logBuf.String(), wantWarn) || !strings.Contains(logBuf.String(), "version=24.4") {
		t.Errorf("expected warning %q in log output, got: %s", wantWarn, logBuf.String())
	}
}

func TestEnsureProtoc_Cached(t *testing.T) {
	tempCache := t.TempDir()
	t.Setenv("AP_CACHE_DIR", tempCache)

	version := "36.2"
	binDir := filepath.Join(tempCache, "tools", "protoc", version, "bin")
	includeDir := filepath.Join(tempCache, "tools", "protoc", version, "include")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(includeDir, 0755); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(binDir, "protoc")
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho fake\n"), 0755); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	ctx := scoped.WithLog(t.Context(), scoped.NewLogger(slog.NewTextHandler(&logBuf, nil)))

	bin, inc, err := EnsureProtoc(ctx, version)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bin != fakeBin {
		t.Errorf("expected bin %s, got %s", fakeBin, bin)
	}
	if inc != includeDir {
		t.Errorf("expected inc %s, got %s", includeDir, inc)
	}
	if logBuf.Len() > 0 {
		t.Errorf("expected no log output at default verbosity when cached, got: %q", logBuf.String())
	}
}

func TestEnsureProtoc_ChecksumMismatch(t *testing.T) {
	tempCache := t.TempDir()
	t.Setenv("AP_CACHE_DIR", tempCache)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("corrupt zip file"))
	}))
	defer server.Close()

	t.Setenv("PROTOC_DOWNLOAD_BASE_URL", server.URL)
	t.Setenv("PROTOC_DOWNLOAD_DIGEST", "sha256:0000000000000000000000000000000000000000000000000000000000000000")

	_, _, err := EnsureProtoc(t.Context(), "36.2")
	if err == nil {
		t.Fatal("expected error on checksum mismatch, got nil")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("expected error to mention checksum mismatch, got: %v", err)
	}
}

func TestDetectRequiredPlugins(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "mixed outputs and plugins",
			args: []string{
				"-I", "proto",
				"--go_out=paths=source_relative:.",
				"--go_opt=module=github.com/example",
				"--go-grpc_out=.",
				"--python_out=.",
				"--plugin=protoc-gen-custom=/usr/bin/custom",
				"--plugin=protoc-gen-extra",
				"proto/foo.proto",
			},
			want: []string{"protoc-gen-extra", "protoc-gen-go", "protoc-gen-go-grpc"},
		},
		{
			name: "explicit plugin before matching out flag",
			args: []string{"--plugin=protoc-gen-sds=/tmp/protoc-gen-sds", "--sds_out=.", "--go_out=."},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "explicit plugin after matching out flag",
			args: []string{"--sds_out=.", "--go_out=.", "--plugin=protoc-gen-sds=/tmp/protoc-gen-sds"},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "explicit plugin short name without prefix",
			args: []string{"--plugin=sds=/tmp/protoc-gen-sds", "--sds_out=.", "--go_out=."},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "explicit plugin path without equals",
			args: []string{"--plugin=/tmp/protoc-gen-sds", "--sds_out=.", "--go_out=."},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "space-separated explicit plugin name=path",
			args: []string{"--plugin", "protoc-gen-sds=/tmp/protoc-gen-sds", "--sds_out=.", "--go_out=."},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "space-separated explicit plugin path",
			args: []string{"--plugin", "/tmp/protoc-gen-sds", "--sds_out=.", "--go_out=."},
			want: []string{"protoc-gen-go"},
		},
		{
			name: "explicit plugin overrides known plugin",
			args: []string{"--plugin=protoc-gen-go=/custom/bin/protoc-gen-go", "--go_out=."},
			want: nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := DetectRequiredPlugins(test.args)
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("DetectRequiredPlugins(%v) = %v, want %v", test.args, got, test.want)
			}
		})
	}
}

func TestEnsurePlugin_Unknown(t *testing.T) {
	_, err := EnsurePlugin(t.Context(), "protoc-gen-unknown", "latest", nil)
	if err == nil {
		t.Fatal("expected error for unknown plugin, got nil")
	}
	if !strings.Contains(err.Error(), "unknown protoc plugin") {
		t.Errorf("expected error to mention unknown protoc plugin, got: %v", err)
	}
}

func TestEnsurePlugin_Cached(t *testing.T) {
	tempCache := t.TempDir()
	t.Setenv("AP_CACHE_DIR", tempCache)

	pluginName := "protoc-gen-go"
	version := "v1.36.12"
	binDir := filepath.Join(tempCache, "tools", "plugins", pluginName, version, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}

	fakeBin := filepath.Join(binDir, pluginName)
	if runtime.GOOS == "windows" {
		fakeBin += ".exe"
	}
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\necho fake\n"), 0755); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	ctx := scoped.WithLog(t.Context(), scoped.NewLogger(slog.NewTextHandler(&logBuf, nil)))

	dir, err := EnsurePlugin(ctx, pluginName, version, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dir != binDir {
		t.Errorf("expected binDir %s, got %s", binDir, dir)
	}
	if logBuf.Len() > 0 {
		t.Errorf("expected no log output at default verbosity when cached, got: %q", logBuf.String())
	}
}

func TestPrepareProtoc_PluginGoVersionGating(t *testing.T) {
	versions, err := parseVersions([]byte("protoc:\n  - version: \"37.0\"\n    assets: {}\nplugins:\n  protoc-gen-go:\n    - version: v1.37.0\n      minGoVersion: go1.27.5\n    - version: v1.36.12\n"))
	if err != nil {
		t.Fatalf("parseVersions failed: %v", err)
	}

	cacheDirectory := t.TempDir()
	t.Setenv("AP_CACHE_DIR", cacheDirectory)
	binSuffix := ""
	if runtime.GOOS == "windows" {
		binSuffix = ".exe"
	}
	for _, binary := range []string{
		filepath.Join(cacheDirectory, "tools", "protoc", "37.0", "bin", "protoc"+binSuffix),
		filepath.Join(cacheDirectory, "tools", "plugins", "protoc-gen-go", "v1.36.12", "bin", "protoc-gen-go"+binSuffix),
		filepath.Join(cacheDirectory, "tools", "plugins", "protoc-gen-go", "v1.37.0", "bin", "protoc-gen-go"+binSuffix),
	} {
		if err := os.MkdirAll(filepath.Dir(binary), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ name, goMod, protoYAML, wantVersion string }{
		{"older go ignores toolchain", "module m\n\ngo 1.27.4\n\ntoolchain go1.27.5\n", "", "v1.36.12"},
		{"matching go selects gated", "module m\n\ngo 1.27.5\n", "", "v1.37.0"},
		{"latest respects gate", "module m\n\ngo 1.27.4\n", "plugins:\n  protoc-gen-go: latest\n", "v1.36.12"},
		{"short name latest respects gate", "module m\n\ngo 1.27.4\n", "plugins:\n  go: latest\n", "v1.36.12"},
		{"explicit pin bypasses gate", "module m\n\ngo 1.27.4\n", "plugins:\n  protoc-gen-go: v1.37.0\n", "v1.37.0"},
		{"short name pin bypasses gate", "module m\n\ngo 1.27.4\n", "plugins:\n  go: 1.37.0\n", "v1.37.0"},
		{"outside go module", "", "", "v1.36.12"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			if tc.goMod != "" {
				if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte(tc.goMod), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.protoYAML != "" {
				if err := os.MkdirAll(filepath.Join(repo, ".ap"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(repo, ".ap", "proto.yaml"), []byte(tc.protoYAML), 0644); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := LoadConfig(repo)
			if err != nil {
				t.Fatalf("LoadConfig failed: %v", err)
			}
			env, err := prepareProtoc(t.Context(), cfg, repo, []string{"--go_out=."}, &versions)
			if err != nil {
				t.Fatalf("prepareProtoc failed: %v", err)
			}
			wantDir := filepath.Join(cacheDirectory, "tools", "plugins", "protoc-gen-go", tc.wantVersion, "bin")
			if len(env.PluginBinDirs) != 1 || env.PluginBinDirs[0] != wantDir {
				t.Errorf("PluginBinDirs = %v, want [%s]", env.PluginBinDirs, wantDir)
			}
		})
	}
}

func TestCustomPluginResolution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake go script requires Unix")
	}

	fakeGoDirectory := t.TempDir()
	const fakeGoScript = `#!/bin/sh
if [ "$1" = "install" ]; then
  printf '%s\n' "$2" >> "$FAKE_GO_LOG"
  printf '#!/bin/sh\n' > "$GOBIN/protoc-gen-foo"
  chmod +x "$GOBIN/protoc-gen-foo"
  exit 0
fi
if [ "$1" = "version" ] && [ "$2" = "-m" ]; then
  printf '\tmod\texample.com/cmd/protoc-gen-foo\tv1.2.3\n'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(fakeGoDirectory, "go"), []byte(fakeGoScript), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeGoDirectory+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, tc := range []struct {
		name, key, spec, directRequested, wantInstallTarget, wantVersion string
		wantWarning                                                      bool
	}{
		{"PrepareProtoc full key module@version", "protoc-gen-foo", "example.com/cmd/protoc-gen-foo@v1.0.0", "", "example.com/cmd/protoc-gen-foo@v1.0.0", "v1.0.0", false},
		{"PrepareProtoc short key module@version", "foo", "example.com/cmd/protoc-gen-foo@v1.0.0", "", "example.com/cmd/protoc-gen-foo@v1.0.0", "v1.0.0", false},
		{"PrepareProtoc full key bare module", "protoc-gen-foo", "example.com/cmd/protoc-gen-foo", "", "example.com/cmd/protoc-gen-foo@latest", "v1.2.3", true},
		{"PrepareProtoc short key bare module", "foo", "example.com/cmd/protoc-gen-foo", "", "example.com/cmd/protoc-gen-foo@latest", "v1.2.3", true},
		{"EnsurePlugin raw module@version", "protoc-gen-foo", "example.com/cmd/protoc-gen-foo@v1.0.0", "example.com/cmd/protoc-gen-foo@v1.0.0", "example.com/cmd/protoc-gen-foo@v1.0.0", "v1.0.0", false},
		{"EnsurePlugin raw bare module", "protoc-gen-foo", "example.com/cmd/protoc-gen-foo", "example.com/cmd/protoc-gen-foo", "example.com/cmd/protoc-gen-foo@latest", "v1.2.3", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cacheDirectory := t.TempDir()
			t.Setenv("AP_CACHE_DIR", cacheDirectory)
			logFile := filepath.Join(t.TempDir(), "go-install.log")
			t.Setenv("FAKE_GO_LOG", logFile)

			var logBuffer bytes.Buffer
			ctx := scoped.WithLog(t.Context(), scoped.NewLogger(slog.NewTextHandler(&logBuffer, nil)))

			var gotDirectory string
			if tc.directRequested == "" {
				protocBinary := filepath.Join(cacheDirectory, "tools", "protoc", "36.2", "bin", "protoc")
				if err := os.MkdirAll(filepath.Dir(protocBinary), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(protocBinary, []byte("#!/bin/sh\n"), 0755); err != nil {
					t.Fatal(err)
				}
				repo := t.TempDir()
				if err := os.MkdirAll(filepath.Join(repo, ".ap"), 0755); err != nil {
					t.Fatal(err)
				}
				protoYAML := fmt.Sprintf("protoc: \"36.2\"\nplugins:\n  %s: %s\n", tc.key, tc.spec)
				if err := os.WriteFile(filepath.Join(repo, ".ap", "proto.yaml"), []byte(protoYAML), 0644); err != nil {
					t.Fatal(err)
				}
				cfg, err := LoadConfig(repo)
				if err != nil {
					t.Fatalf("LoadConfig failed: %v", err)
				}
				env, err := PrepareProtoc(ctx, cfg, repo, []string{"--foo_out=."})
				if err != nil {
					t.Fatalf("PrepareProtoc failed: %v", err)
				}
				if len(env.PluginBinDirs) != 1 {
					t.Fatalf("PluginBinDirs = %v, want 1 entry", env.PluginBinDirs)
				}
				gotDirectory = env.PluginBinDirs[0]
			} else {
				var err error
				gotDirectory, err = EnsurePlugin(ctx, "protoc-gen-foo", tc.directRequested, map[string]string{tc.key: tc.spec})
				if err != nil {
					t.Fatalf("EnsurePlugin failed: %v", err)
				}
			}

			wantDirectory := filepath.Join(cacheDirectory, "tools", "plugins", "protoc-gen-foo", tc.wantVersion, "bin")
			if gotDirectory != wantDirectory {
				t.Errorf("plugin bin dir = %q, want %q", gotDirectory, wantDirectory)
			}
			gotLog, err := os.ReadFile(logFile)
			if err != nil {
				t.Fatalf("failed to read fake go install log: %v", err)
			}
			if gotInstallTarget := strings.TrimSpace(string(gotLog)); gotInstallTarget != tc.wantInstallTarget {
				t.Errorf("go install arg = %q, want %q", gotInstallTarget, tc.wantInstallTarget)
			}
			if hasWarning := strings.Contains(logBuffer.String(), "resolving @latest via go install"); hasWarning != tc.wantWarning {
				t.Errorf("warning logged = %v, want %v (logs: %s)", hasWarning, tc.wantWarning, logBuffer.String())
			}
		})
	}
}

func TestEnsureProtoc_RealDownloadAndExecute(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real download and execution in short mode")
	}

	tempCache := t.TempDir()
	t.Setenv("AP_CACHE_DIR", tempCache)

	ctx := t.Context()
	protocBin, includeDir, err := EnsureProtoc(ctx, "36.2")
	if err != nil {
		t.Fatalf("failed to ensure protoc: %v", err)
	}

	if fi, err := os.Stat(protocBin); err != nil || fi.IsDir() {
		t.Fatalf("protoc binary not found at %s: %v", protocBin, err)
	}
	if fi, err := os.Stat(includeDir); err != nil || !fi.IsDir() {
		t.Fatalf("include dir not found at %s: %v", includeDir, err)
	}

	cmd := exec.CommandContext(ctx, protocBin, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("failed to run protoc --version: %v\nOutput: %s", err, string(out))
	}
	if !strings.Contains(string(out), "libprotoc") && !strings.Contains(string(out), "protoc") {
		t.Errorf("unexpected output from protoc --version: %s", string(out))
	}
}

func TestFetchGitHubRelease_AuthorizationHeader(t *testing.T) {
	var gotAuthHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte(`{"tag_name": "v36.2", "assets": []}`)); err != nil {
			return
		}
	}))
	defer server.Close()

	ctx := scoped.WithHTTPClient(t.Context(), server.Client())

	t.Setenv("GITHUB_TOKEN", "test-bearer-token")
	_, err := fetchGitHubRelease(ctx, server.URL)
	if err != nil {
		t.Fatalf("fetchGitHubRelease failed: %v", err)
	}

	wantAuth := "Bearer test-bearer-token"
	if gotAuthHeader != wantAuth {
		t.Errorf("got Authorization %q, want %q", gotAuthHeader, wantAuth)
	}
}
