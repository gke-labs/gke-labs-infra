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
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/fetch"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/github"
	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
)

// KnownGoPlugins maps standard plugin names to their Go module paths.
var KnownGoPlugins = map[string]string{
	"protoc-gen-go":      "google.golang.org/protobuf/cmd/protoc-gen-go",
	"protoc-gen-go-grpc": "google.golang.org/grpc/cmd/protoc-gen-go-grpc",
}

// protocBuiltinGenerators lists output targets handled natively by protoc that do not require external plugins.
var protocBuiltinGenerators = map[string]bool{
	"cpp":    true,
	"csharp": true,
	"java":   true,
	"kotlin": true,
	"objc":   true,
	"php":    true,
	"python": true,
	"pyi":    true,
	"ruby":   true,
}

var (
	protocMu sync.Mutex
	pluginMu sync.Mutex
)

// ResolveProtocAsset returns the expected protobuf release asset filename for the given version and target OS/arch.
func ResolveProtocAsset(version, goos, goarch string) (string, error) {
	normalizedVer := strings.TrimPrefix(version, "v")
	switch goos {
	case "linux":
		var archPart string
		switch goarch {
		case "amd64":
			archPart = "x86_64"
		case "arm64":
			archPart = "aarch_64"
		case "386":
			archPart = "x86_32"
		case "ppc64le":
			archPart = "ppcle_64"
		case "s390x":
			archPart = "s390_64"
		default:
			return "", fmt.Errorf("unsupported linux architecture: %s", goarch)
		}
		return fmt.Sprintf("protoc-%s-linux-%s.zip", normalizedVer, archPart), nil
	case "darwin":
		var archPart string
		switch goarch {
		case "amd64":
			archPart = "x86_64"
		case "arm64":
			archPart = "aarch_64"
		default:
			return "", fmt.Errorf("unsupported darwin architecture: %s", goarch)
		}
		return fmt.Sprintf("protoc-%s-osx-%s.zip", normalizedVer, archPart), nil
	case "windows":
		var archPart string
		switch goarch {
		case "amd64":
			archPart = "win64"
		case "386":
			archPart = "win32"
		default:
			return "", fmt.Errorf("unsupported windows architecture: %s", goarch)
		}
		return fmt.Sprintf("protoc-%s-%s.zip", normalizedVer, archPart), nil
	default:
		return "", fmt.Errorf("unsupported operating system: %s", goos)
	}
}

type githubRelease = github.Release
type githubAsset = github.Asset

// EnsureProtoc ensures that protoc is downloaded, verified against the release digest (if available),
// extracted into the cache directory, and executable.
// If version is "latest" or empty, it resolves from versions.yaml without network round-trips.
// If version is found in versions.yaml, it uses the embedded digest without network round-trips.
// If version is not in versions.yaml, it logs a warning and falls back to querying the GitHub API.
func EnsureProtoc(ctx context.Context, version string) (protocBin string, includeDir string, err error) {
	protocMu.Lock()
	defer protocMu.Unlock()

	cacheRoot, err := fileutils.CacheDir()
	if err != nil {
		return "", "", err
	}

	binName := "protoc"
	if runtime.GOOS == "windows" {
		binName = "protoc.exe"
	}

	// Fast path for pinned versions already cached and executable
	if version != "" && version != "latest" {
		normalizedVer := strings.TrimPrefix(version, "v")
		installDir := filepath.Join(cacheRoot, "tools", "protoc", normalizedVer)
		binPath := filepath.Join(installDir, "bin", binName)
		if fileutils.IsExecutable(binPath) {
			scoped.Log(ctx).Fine("Using protoc", "version", normalizedVer)
			return binPath, filepath.Join(installDir, "include"), nil
		}
	}

	// 1. Resolve release metadata and download URL
	resolvedVer, downloadURL, expectedDigest, err := resolveProtocRelease(ctx, version)
	if err != nil {
		return "", "", err
	}

	if envDigest := os.Getenv("PROTOC_DOWNLOAD_DIGEST"); envDigest != "" {
		expectedDigest = envDigest
	}
	if baseURL := os.Getenv("PROTOC_DOWNLOAD_BASE_URL"); baseURL != "" {
		assetName, assetErr := ResolveProtocAsset(resolvedVer, runtime.GOOS, runtime.GOARCH)
		if assetErr != nil {
			return "", "", assetErr
		}
		downloadURL = fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), assetName)
	}

	installDir := filepath.Join(cacheRoot, "tools", "protoc", resolvedVer)
	binPath := filepath.Join(installDir, "bin", binName)
	if fileutils.IsExecutable(binPath) {
		scoped.Log(ctx).Fine("Using protoc", "version", resolvedVer)
		return binPath, filepath.Join(installDir, "include"), nil
	}

	// 2. Download the release archive
	tmpZip, err := fetch.Download(ctx, downloadURL, expectedDigest, cacheRoot)
	if err != nil {
		return "", "", err
	}
	defer func() {
		if rmErr := os.Remove(tmpZip); rmErr != nil && !os.IsNotExist(rmErr) {
			scoped.Log(ctx).Fine("failed to remove temporary file", "path", tmpZip, "error", rmErr)
		}
	}()

	// 3. Extract and install archive into installDir
	return installProtocZip(ctx, tmpZip, installDir, binName, resolvedVer)
}

func resolveProtocRelease(ctx context.Context, version string) (resolvedVer, downloadURL, expectedDigest string, err error) {
	requestedVer := strings.TrimSpace(version)
	if requestedVer == "" || requestedVer == "latest" {
		goVersion, err := gotool.NearestGoVersion("")
		if err != nil {
			return "", "", "", err
		}
		rel := Latest(goVersion)
		if rel == nil {
			return "", "", "", fmt.Errorf("no protoc releases found in versions.yaml")
		}
		resolvedVer = rel.Version
		assetName, err := ResolveProtocAsset(resolvedVer, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return "", "", "", err
		}
		digest, ok := rel.Assets[assetName]
		if !ok || digest == "" {
			return "", "", "", fmt.Errorf("protoc %s has no asset %s in versions.yaml", resolvedVer, assetName)
		}
		baseURL := os.Getenv("PROTOC_DOWNLOAD_BASE_URL")
		if baseURL == "" {
			baseURL = fmt.Sprintf("https://github.com/protocolbuffers/protobuf/releases/download/v%s", resolvedVer)
		}
		return resolvedVer, fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), assetName), digest, nil
	}

	if rel, ok := Lookup(requestedVer); ok {
		resolvedVer = rel.Version
		assetName, err := ResolveProtocAsset(resolvedVer, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			return "", "", "", err
		}
		digest, ok := rel.Assets[assetName]
		if !ok || digest == "" {
			return "", "", "", fmt.Errorf("protoc %s has no asset %s in versions.yaml", resolvedVer, assetName)
		}
		baseURL := os.Getenv("PROTOC_DOWNLOAD_BASE_URL")
		if baseURL == "" {
			baseURL = fmt.Sprintf("https://github.com/protocolbuffers/protobuf/releases/download/v%s", resolvedVer)
		}
		return resolvedVer, fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), assetName), digest, nil
	}

	// On a miss: warn and resolve from GitHub API
	scoped.Log(ctx).Warn("protoc is not in versions.yaml; resolving it from the GitHub API, which is rate limited; run 'ap tool update-versions' to add it", "version", requestedVer)
	return resolvePinnedProtocRelease(ctx, requestedVer)
}

const gitHubAPITimeout = 5 * time.Minute

func resolvePinnedProtocRelease(ctx context.Context, version string) (resolvedVer, downloadURL, expectedDigest string, err error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, gitHubAPITimeout)
		defer cancel()
	}

	resolvedVer = strings.TrimPrefix(version, "v")
	assetName, err := ResolveProtocAsset(resolvedVer, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", "", "", err
	}

	baseURL := os.Getenv("PROTOC_DOWNLOAD_BASE_URL")
	if baseURL != "" {
		return resolvedVer, fmt.Sprintf("%s/%s", strings.TrimRight(baseURL, "/"), assetName), os.Getenv("PROTOC_DOWNLOAD_DIGEST"), nil
	}

	apiBase := os.Getenv("PROTOC_GITHUB_API_BASE_URL")
	if apiBase == "" {
		apiBase = "https://api.github.com"
	}

	// GitHub releases for protobuf use two tag conventions: "v<version>" (modern releases)
	// and "<version>" (legacy releases). Try "v<version>" first, then fall back to "<version>".
	candidateTags := []string{"v" + resolvedVer, resolvedVer}
	var rel *githubRelease
	var lastErr error
	for _, tag := range candidateTags {
		tagURL := fmt.Sprintf("%s/repos/protocolbuffers/protobuf/releases/tags/%s", strings.TrimRight(apiBase, "/"), tag)
		rel, lastErr = fetchGitHubRelease(ctx, tagURL)
		if lastErr == nil {
			break
		}
		// A rate-limited first attempt exhausts the quota; do not try the second tag format.
		if isRateLimitError(lastErr) {
			return "", "", "", lastErr
		}
	}
	if lastErr != nil {
		return "", "", "", fmt.Errorf("failed to fetch release for protoc %s: %w", resolvedVer, lastErr)
	}

	asset, found := findAsset(rel.Assets, assetName)
	if !found {
		return "", "", "", fmt.Errorf("release %s has no asset %s", resolvedVer, assetName)
	}

	return resolvedVer, asset.BrowserDownloadURL, asset.Digest, nil
}

func installProtocZip(ctx context.Context, zipPath, installDir, binName, resolvedVer string) (protocBin, includeDir string, err error) {
	if err := os.MkdirAll(installDir, 0755); err != nil {
		return "", "", fmt.Errorf("failed to create protoc directory %s: %w", installDir, err)
	}

	if err := extractZip(ctx, zipPath, installDir); err != nil {
		return "", "", fmt.Errorf("failed to extract protoc zip: %w", err)
	}

	protocBin = filepath.Join(installDir, "bin", binName)
	if err := os.Chmod(protocBin, 0755); err != nil {
		return "", "", fmt.Errorf("failed to chmod protoc binary %s: %w", protocBin, err)
	}

	scoped.Log(ctx).Info("installed tool", "tool", "protoc", "version", resolvedVer, "path", protocBin)
	return protocBin, filepath.Join(installDir, "include"), nil
}

// EnsurePlugin ensures that the specified Go plugin is installed and cached under its exact module version.
// If requestedVer is "latest" or empty, it checks versions.yaml.
// If not found in versions.yaml or config, it warns and runs `go install <module>@latest`.
func EnsurePlugin(ctx context.Context, pluginName, requestedVer string, cfgPlugins map[string]string) (string, error) {
	pluginMu.Lock()
	defer pluginMu.Unlock()

	spec, err := resolvePluginSpec(pluginName, requestedVer, cfgPlugins)
	if err != nil {
		return "", err
	}
	normalizedName, module, requestedVer := spec.name, spec.module, spec.version

	cacheRoot, err := fileutils.CacheDir()
	if err != nil {
		return "", err
	}

	binName := normalizedName
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}

	var targetVer string
	if requestedVer != "" && requestedVer != "latest" {
		targetVer = requestedVer
	} else {
		if module == KnownGoPlugins[normalizedName] {
			goVersion, err := gotool.NearestGoVersion("")
			if err != nil {
				return "", err
			}
			if yamlVer, ok := PluginVersion(normalizedName, goVersion); ok {
				targetVer = yamlVer
			}
		}
		if targetVer == "" {
			scoped.Log(ctx).Warn("plugin is not in versions.yaml; resolving @latest via go install; run 'ap tool update-versions' to pin it", "plugin", normalizedName)
			targetVer = "latest"
		}
	}

	// If a specific version is requested, check if it's already cached
	if targetVer != "latest" {
		ver := targetVer
		if !strings.HasPrefix(ver, "v") {
			ver = "v" + ver
		}
		targetBinDir := filepath.Join(cacheRoot, "tools", "plugins", normalizedName, ver, "bin")
		targetBin := filepath.Join(targetBinDir, binName)
		if fileutils.IsExecutable(targetBin) {
			scoped.Log(ctx).Fine("Using plugin", "name", normalizedName, "version", ver)
			return targetBinDir, nil
		}

		if err := os.MkdirAll(targetBinDir, 0755); err != nil {
			return "", fmt.Errorf("failed to create plugin directory %s: %w", targetBinDir, err)
		}

		cmd := exec.CommandContext(ctx, "go", "install", fmt.Sprintf("%s@%s", module, ver))
		cmd.Env = append(os.Environ(), "GOBIN="+targetBinDir, "GOTOOLCHAIN=auto")
		output, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("failed to install plugin %s@%s: %w\n%s", normalizedName, ver, err, strings.TrimSpace(string(output)))
		}

		if !fileutils.IsExecutable(targetBin) {
			return "", fmt.Errorf("expected plugin binary was not produced at %s", targetBin)
		}
		if err := os.Chmod(targetBin, 0755); err != nil {
			return "", fmt.Errorf("failed to chmod plugin binary %s: %w", targetBin, err)
		}

		scoped.Log(ctx).Info("installed tool", "tool", normalizedName, "version", ver, "path", targetBin)
		return targetBinDir, nil
	}

	// For @latest: install to a staging dir, inspect version with `go version -m`, then cache under it
	stagingBinDir := filepath.Join(cacheRoot, "tools", "plugins", normalizedName, ".staging", "bin")
	stagingBin := filepath.Join(stagingBinDir, binName)
	stagingDir := filepath.Dir(stagingBinDir)
	if err := os.RemoveAll(stagingDir); err != nil {
		scoped.Log(ctx).Fine("failed to remove existing staging directory", "path", stagingDir, "error", err)
	}
	if err := os.MkdirAll(stagingBinDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create staging directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(stagingDir); err != nil {
			scoped.Log(ctx).Fine("failed to cleanup staging directory", "path", stagingDir, "error", err)
		}
	}()

	cmd := exec.CommandContext(ctx, "go", "install", module+"@latest")
	cmd.Env = append(os.Environ(), "GOBIN="+stagingBinDir, "GOTOOLCHAIN=auto")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("failed to install %s@latest: %w\n%s", normalizedName, err, strings.TrimSpace(string(output)))
	}

	resolvedVer, err := readPluginVersion(ctx, stagingBin)
	if err != nil || resolvedVer == "" {
		resolvedVer = "latest"
	}

	targetBinDir := filepath.Join(cacheRoot, "tools", "plugins", normalizedName, resolvedVer, "bin")
	targetBin := filepath.Join(targetBinDir, binName)
	if err := os.MkdirAll(targetBinDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create target plugin directory: %w", err)
	}

	// Move staging binary to target
	if err := os.Rename(stagingBin, targetBin); err != nil {
		// If rename fails (e.g. cross-device), copy
		if copyErr := fileutils.CopyFile(ctx, stagingBin, targetBin, 0755); copyErr != nil {
			return "", fmt.Errorf("failed to copy binary to cache: %w", copyErr)
		}
	}
	if err := os.Chmod(targetBin, 0755); err != nil {
		return "", fmt.Errorf("failed to chmod plugin binary %s: %w", targetBin, err)
	}

	scoped.Log(ctx).Info("installed tool", "tool", normalizedName, "version", resolvedVer, "path", targetBin)
	return targetBinDir, nil
}

type pluginSpec struct {
	name, module, version string
}

func validatePluginVersion(version string) error {
	if version == "" || strings.HasPrefix(version, ".") || strings.Contains(version, "..") ||
		strings.ContainsAny(version, "/\\@") || strings.IndexFunc(version, unicode.IsSpace) != -1 {
		return fmt.Errorf("invalid plugin version %q", version)
	}
	return nil
}

func validatePluginModule(module string) error {
	if !strings.Contains(module, "/") || strings.HasPrefix(module, ".") || strings.HasPrefix(module, "/") ||
		strings.Contains(module, "..") || strings.ContainsAny(module, "\\@") || strings.IndexFunc(module, unicode.IsSpace) != -1 {
		return fmt.Errorf("invalid plugin module path %q", module)
	}
	return nil
}

func parseCustomPluginSpec(spec string) (string, string, error) {
	module, version, hasAt := strings.Cut(spec, "@")
	if err := validatePluginModule(module); err != nil {
		return "", "", err
	}
	if hasAt {
		if err := validatePluginVersion(version); err != nil {
			return "", "", err
		}
	}
	return module, version, nil
}

func resolvePluginSpec(pluginName, requestedVersion string, configPlugins map[string]string) (pluginSpec, error) {
	normalizedName := normalizePluginName(pluginName)
	configSpec := configPlugins[normalizedName]
	if configSpec == "" {
		configSpec = configPlugins[strings.TrimPrefix(normalizedName, "protoc-gen-")]
	}

	var module, configVersion string
	if strings.ContainsAny(configSpec, "@/") {
		var err error
		module, configVersion, err = parseCustomPluginSpec(configSpec)
		if err != nil {
			return pluginSpec{}, fmt.Errorf("plugin %q: %w", pluginName, err)
		}
	} else {
		knownModule, ok := KnownGoPlugins[normalizedName]
		if !ok {
			return pluginSpec{}, fmt.Errorf("unknown protoc plugin %q: to use custom plugins, declare them in .ap/proto.yaml under plugins with their Go module path (e.g. %s: <module>@<version>)", pluginName, pluginName)
		}
		module, configVersion = knownModule, configSpec
		if configVersion != "" {
			if err := validatePluginVersion(configVersion); err != nil {
				return pluginSpec{}, fmt.Errorf("plugin %q: %w", pluginName, err)
			}
		}
	}

	version := configVersion
	if requestedVersion != "" && requestedVersion != configSpec && requestedVersion != module {
		if err := validatePluginVersion(requestedVersion); err != nil {
			return pluginSpec{}, fmt.Errorf("plugin %q: %w", pluginName, err)
		}
		if requestedVersion != "latest" || version == "" {
			version = requestedVersion
		}
	}

	return pluginSpec{name: normalizedName, module: module, version: version}, nil
}

func readPluginVersion(ctx context.Context, binPath string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "version", "-m", binPath)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "mod" {
			return fields[2], nil
		}
	}
	return "", fmt.Errorf("module version not found in build info")
}

// RateLimitError represents a rate limit failure from GitHub API.
type RateLimitError = github.RateLimitError

func isRateLimitError(err error) bool {
	return github.IsRateLimitError(err)
}

func fetchGitHubRelease(ctx context.Context, url string) (*githubRelease, error) {
	return github.FetchRelease(ctx, url)
}

func findAsset(assets []githubAsset, name string) (githubAsset, bool) {
	return github.FindAsset(assets, name)
}
