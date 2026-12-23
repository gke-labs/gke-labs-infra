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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/govulncheck"
	"gopkg.in/yaml.v3"
)

// CacheKeyOptions configures computation of the CI tool cache key.
type CacheKeyOptions struct {
	RepoRoot string
	Job      string
	GOOS     string
	GOARCH   string
}

// CacheKeyResult contains the managed tools cache path and GitHub Actions cache keys.
type CacheKeyResult struct {
	Path       string
	Key        string
	RestoreKey string
}

// ComputeCacheKey computes the managed tools cache directory and deterministic
// cache keys from GOOS, GOARCH, optional job name, resolved tool versions,
// go.mod go/toolchain directives (ignoring unrelated require lines),
// per-module govulncheck versions, and .ap/go.yaml toolchain settings.
func ComputeCacheKey(options CacheKeyOptions) (CacheKeyResult, error) {
	cacheDirectory, err := fileutils.CacheDir()
	if err != nil {
		return CacheKeyResult{}, err
	}
	goos := fallbackString(options.GOOS, runtime.GOOS)
	goarch := fallbackString(options.GOARCH, runtime.GOARCH)
	repoRoot, err := resolveCacheKeyRepoRoot(options.RepoRoot)
	if err != nil {
		return CacheKeyResult{}, err
	}

	restoreKey := fmt.Sprintf("ap-tools-%s-%s-", goos, goarch)
	if job := sanitizeCacheKeySegment(options.Job); job != "" {
		restoreKey = fmt.Sprintf("ap-tools-%s-%s-%s-", job, goos, goarch)
	}

	fingerprint, err := buildToolFingerprint(repoRoot, goos, goarch)
	if err != nil {
		return CacheKeyResult{}, err
	}
	sum := sha256.Sum256([]byte(fingerprint))
	return CacheKeyResult{
		Path:       filepath.Join(cacheDirectory, "tools"),
		Key:        restoreKey + hex.EncodeToString(sum[:])[:16],
		RestoreKey: restoreKey,
	}, nil
}

func buildToolFingerprint(repoRoot, goos, goarch string) (string, error) {
	var builder strings.Builder
	builder.WriteString("os=" + goos + "\narch=" + goarch + "\n")

	tools := All()
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	for _, registeredTool := range tools {
		if registeredTool.ResolveVersion == nil {
			continue
		}
		version, err := registeredTool.ResolveVersion(repoRoot)
		if err != nil {
			return "", fmt.Errorf("failed to resolve %s version: %w", registeredTool.Name, err)
		}
		builder.WriteString("tool:" + registeredTool.Name + "=" + version + "\n")
	}

	goEntries, err := collectGoToolchainEntries(repoRoot)
	if err != nil {
		return "", err
	}
	for _, item := range goEntries {
		builder.WriteString(item + "\n")
	}
	return builder.String(), nil
}

func collectGoToolchainEntries(repoRoot string) ([]string, error) {
	var entries []string
	err := filepath.WalkDir(repoRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := entry.Name()
		if entry.IsDir() {
			switch name {
			case ".git", ".build", "vendor", "node_modules", "testdata":
				return filepath.SkipDir
			}
			return nil
		}

		relativePath, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		relativePath = filepath.ToSlash(relativePath)

		switch {
		case name == "go.mod":
			toolchainVersion, goVersion, err := gotool.ParseGoMod(path)
			if err != nil {
				return err
			}
			govulncheckVersion, err := govulncheck.ResolveVersion(filepath.Dir(path), repoRoot)
			if err != nil {
				return err
			}
			entries = append(entries, fmt.Sprintf("gomod:%s=go:%s,toolchain:%s,govulncheck:%s", relativePath, goVersion, toolchainVersion, govulncheckVersion))
		case name == "go.yaml" && filepath.Base(filepath.Dir(path)) == ".ap":
			toolchain, err := readGoYAMLToolchain(path)
			if err != nil {
				return err
			}
			if toolchain != "" {
				entries = append(entries, fmt.Sprintf("goyaml:%s=toolchain:%s", relativePath, toolchain))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)
	return entries, nil
}

func readGoYAMLToolchain(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Toolchain string `yaml:"toolchain"`
	}
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return "", fmt.Errorf("invalid %s: %w", path, err)
	}
	return strings.TrimSpace(parsed.Toolchain), nil
}

func resolveCacheKeyRepoRoot(repoRoot string) (string, error) {
	if repoRoot != "" {
		return repoRoot, nil
	}
	if found := FindRepoRoot(); found != "" {
		return found, nil
	}
	return os.Getwd()
}

func fallbackString(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func sanitizeCacheKeySegment(segment string) string {
	segment = strings.TrimSpace(segment)
	if segment == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		default:
			return '-'
		}
	}, segment)
}
