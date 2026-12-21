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

// Package govulncheck manages pinned govulncheck binaries built with the resolved Go toolchain.
package govulncheck

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	goversion "go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/config"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
	"gopkg.in/yaml.v3"
)

const (
	modulePath               = "golang.org/x/vuln"
	installTarget            = "golang.org/x/vuln/cmd/govulncheck"
	maxInstallAttempts       = 4
	initialInstallRetryDelay = 500 * time.Millisecond
)

//go:embed versions.yaml
var versionsYAML []byte

var (
	parsedReleases []toolversions.Release
	ensureMu       sync.Mutex
)

type versionsData struct {
	Govulncheck []toolversions.Release `yaml:"govulncheck"`
}

// Config represents the configuration in .ap/govulncheck.yaml.
type Config struct {
	Govulncheck string `json:"govulncheck"`
}

func init() {
	releases, err := toolversions.Parse(versionsYAML, "govulncheck")
	if err != nil {
		panic(fmt.Sprintf("failed to parse embedded govulncheck versions.yaml: %v", err))
	}
	parsedReleases = releases
}

// Latest returns the newest govulncheck release whose MinGoVersion gate is satisfied
// by goVersion (or that is ungated).
func Latest(goVersion string) *toolversions.Release {
	return toolversions.Latest(parsedReleases, goVersion)
}

// LoadConfig reads .ap/govulncheck.yaml from repoRoot (or cwd if repoRoot is empty).
// Returns an empty version string when the file is absent or leaves the version unset.
func LoadConfig(repoRoot string) (string, error) {
	configDir := repoRoot
	if configDir == "" {
		workingDir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		configDir = workingDir
	}
	configFile := filepath.Join(configDir, ".ap", "govulncheck.yaml")
	var fileConfig Config
	found, err := config.LoadYAML(configFile, &fileConfig)
	if err != nil || !found {
		return "", err
	}
	return strings.TrimSpace(fileConfig.Govulncheck), nil
}

// ResolveVersion resolves the govulncheck version for dir within repoRoot.
// Explicit pins in .ap/govulncheck.yaml take precedence; otherwise the newest release
// in versions.yaml whose minGoVersion gate is satisfied by the nearest go.mod is used.
func ResolveVersion(dir, repoRoot string) (string, error) {
	pinned, err := LoadConfig(repoRoot)
	if err != nil {
		return "", err
	}
	if pinned != "" && pinned != "latest" {
		return normalizeTag(pinned), nil
	}
	goVersion, err := gotool.NearestGoVersionInDir(dir, repoRoot)
	if err != nil {
		return "", err
	}
	release := Latest(goVersion)
	if release == nil {
		return "", fmt.Errorf("no govulncheck releases found in versions.yaml")
	}
	return normalizeTag(release.Version), nil
}

func normalizeTag(version string) string {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" || trimmed == "latest" || strings.HasPrefix(trimmed, "v") {
		return trimmed
	}
	return "v" + trimmed
}

func resolveGoDownloadVersion(version string) string {
	normalized := gotool.NormalizeVersion(version)
	if strings.Count(normalized, ".") == 1 && goversion.IsValid(normalized) && goversion.Compare(normalized, "go1.21") >= 0 {
		if latest := gotool.LatestGo(); latest != nil && strings.HasPrefix(latest.Version, normalized+".") {
			return latest.Version
		}
		return normalized + ".0"
	}
	return normalized
}

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "govulncheck.exe"
	}
	return "govulncheck"
}

// Installed holds the cached govulncheck binary and the Go binary used to build it.
type Installed struct {
	Binary   string
	GoBinary string
}

// EnsureForDir resolves the govulncheck version and Go toolchain for dir within repoRoot,
// builds and caches the binary under AP_CACHE_DIR if needed, and returns both binary paths.
func EnsureForDir(ctx context.Context, repoRoot, dir string) (Installed, error) {
	targetDir := dir
	if targetDir == "" {
		targetDir = repoRoot
	}
	version, err := ResolveVersion(targetDir, repoRoot)
	if err != nil {
		return Installed{}, err
	}
	goToolchain, err := gotool.ResolveVersion(targetDir, repoRoot)
	if err != nil {
		return Installed{}, err
	}
	goToolchain = resolveGoDownloadVersion(goToolchain)
	goBinary, err := gotool.EnsureGo(ctx, goToolchain)
	if err != nil {
		return Installed{}, fmt.Errorf("failed to prepare go %s for govulncheck: %w", goToolchain, err)
	}
	binary, err := ensure(ctx, version, goToolchain, goBinary)
	if err != nil {
		return Installed{}, err
	}
	return Installed{Binary: binary, GoBinary: goBinary}, nil
}

func ensure(ctx context.Context, version, goToolchain, goBinary string) (string, error) {
	resolvedVersion := normalizeTag(version)
	if resolvedVersion == "" || resolvedVersion == "latest" {
		return "", fmt.Errorf("invalid govulncheck version %q: must be a pinned version", version)
	}
	resolvedGo := gotool.NormalizeVersion(goToolchain)
	if resolvedGo == "" {
		return "", fmt.Errorf("invalid Go toolchain version %q", goToolchain)
	}
	if strings.TrimSpace(goBinary) == "" {
		return "", fmt.Errorf("go binary path must not be empty")
	}

	ensureMu.Lock()
	defer ensureMu.Unlock()

	cacheRoot, err := fileutils.CacheDir()
	if err != nil {
		return "", fmt.Errorf("failed to determine cache dir: %w", err)
	}

	installDir := filepath.Join(cacheRoot, "tools", "govulncheck", resolvedVersion, resolvedGo)
	binaryPath := filepath.Join(installDir, "bin", binaryName())

	if fileutils.IsExecutable(binaryPath) {
		scoped.Log(ctx).Fine("Using govulncheck", "version", resolvedVersion, "go", resolvedGo, "path", binaryPath)
		return binaryPath, nil
	}

	if err := os.MkdirAll(installDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create govulncheck cache directory %s: %w", installDir, err)
	}

	stagingDir, err := os.MkdirTemp(installDir, ".staging-*")
	if err != nil {
		return "", fmt.Errorf("failed to create govulncheck staging directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(stagingDir); removeErr != nil && !os.IsNotExist(removeErr) {
			scoped.Log(ctx).Fine("failed to remove govulncheck staging directory", "path", stagingDir, "error", removeErr)
		}
	}()

	target := fmt.Sprintf("%s@%s", installTarget, resolvedVersion)
	if err := goInstallWithRetry(ctx, goBinary, target, stagingDir, resolvedVersion); err != nil {
		return "", err
	}

	stagedBinary := filepath.Join(stagingDir, binaryName())
	if !fileutils.IsExecutable(stagedBinary) {
		return "", fmt.Errorf("expected govulncheck binary was not produced at %s", stagedBinary)
	}
	if err := os.Chmod(stagedBinary, 0755); err != nil {
		return "", fmt.Errorf("failed to chmod staged govulncheck binary %s: %w", stagedBinary, err)
	}

	if err := os.MkdirAll(filepath.Dir(binaryPath), 0755); err != nil {
		return "", fmt.Errorf("failed to create govulncheck bin directory: %w", err)
	}
	if err := os.Rename(stagedBinary, binaryPath); err != nil {
		if fileutils.IsExecutable(binaryPath) {
			return binaryPath, nil
		}
		if copyError := fileutils.CopyFile(ctx, stagedBinary, binaryPath, 0755); copyError != nil {
			return "", fmt.Errorf("failed to install govulncheck binary to %s: %w", binaryPath, copyError)
		}
	}

	scoped.Log(ctx).Info("installed tool", "tool", "govulncheck", "version", resolvedVersion, "go", resolvedGo, "path", binaryPath)
	return binaryPath, nil
}

func goInstallWithRetry(ctx context.Context, goBinary, target, stagingDir, version string) error {
	env := gotool.Env(os.Environ(), goBinary)
	env = replaceEnv(env, "GOBIN", stagingDir)
	env = replaceEnv(env, "GOWORK", "off")

	for attempt := 0; attempt < maxInstallAttempts; attempt++ {
		command := exec.CommandContext(ctx, goBinary, "install", target)
		command.Dir = stagingDir
		command.Env = env
		output, err := command.CombinedOutput()
		if err == nil {
			return nil
		}

		outputText := strings.TrimSpace(string(output))
		if ctx.Err() != nil || !isTransientGoInstallError(outputText) || attempt+1 >= maxInstallAttempts {
			return fmt.Errorf("failed to install govulncheck %s: %w\n%s", version, err, outputText)
		}

		delay := initialInstallRetryDelay << attempt
		scoped.Log(ctx).Warn("go install failed transiently, retrying", "tool", "govulncheck", "version", version, "attempt", attempt+1, "wait", delay)
		select {
		case <-ctx.Done():
			return fmt.Errorf("failed to install govulncheck %s: %w", version, ctx.Err())
		case <-time.After(delay):
		}
	}
	return fmt.Errorf("failed to install govulncheck %s", version)
}

func isTransientGoInstallError(output string) bool {
	lower := strings.ToLower(output)
	for _, token := range []string{
		"tls handshake timeout",
		"i/o timeout",
		"context deadline exceeded",
		"connection reset by peer",
		"connection refused",
		"unexpected eof",
		": eof",
		"temporary failure in name resolution",
		"no such host",
		"network is unreachable",
		"server misbehaving",
		"remote error: tls:",
		"500 internal server error",
		"502 bad gateway",
		"503 service unavailable",
		"504 gateway timeout",
		"429 too many requests",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func replaceEnv(env []string, key, value string) []string {
	prefix := key + "="
	filtered := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		filtered = append(filtered, entry)
	}
	return append(filtered, prefix+value)
}

// Update fetches the newest stable golang.org/x/vuln release via 'go list -m -versions'
// and merges it into ap/pkg/tool/govulncheck/versions.yaml, preserving older entries.
func Update(ctx context.Context, repoRoot string) error {
	command := exec.CommandContext(ctx, "go", "list", "-m", "-versions", modulePath)
	command.Env = replaceEnv(os.Environ(), "GOTOOLCHAIN", "auto")
	output, err := command.Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && len(exitError.Stderr) > 0 {
			return fmt.Errorf("failed to list versions for %s: %w\n%s", modulePath, err, strings.TrimSpace(string(exitError.Stderr)))
		}
		return fmt.Errorf("failed to list versions for %s: %w", modulePath, err)
	}

	fields := strings.Fields(string(output))
	if len(fields) < 2 {
		return fmt.Errorf("no versions returned for %s", modulePath)
	}

	var newest string
	for i := len(fields) - 1; i >= 1; i-- {
		if !strings.Contains(fields[i], "-") {
			newest = fields[i]
			break
		}
	}
	if newest == "" {
		newest = fields[len(fields)-1]
	}

	targetPath := filepath.Join(repoRoot, "ap", "pkg", "tool", "govulncheck", "versions.yaml")
	existing, err := toolversions.ReadFile(targetPath, "govulncheck")
	if err != nil {
		return err
	}
	merged := toolversions.Merge(existing, []toolversions.Release{{Version: newest}})

	data, err := yaml.Marshal(&versionsData{Govulncheck: merged})
	if err != nil {
		return fmt.Errorf("failed to marshal govulncheck versions data: %w", err)
	}
	if err := fileutils.WriteFileAtomic(ctx, targetPath, data, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", targetPath, err)
	}
	return nil
}
