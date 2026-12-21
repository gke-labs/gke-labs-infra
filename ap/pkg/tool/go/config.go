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
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/config"
	"golang.org/x/mod/modfile"
)

// ResolveVersion determines which Go toolchain version to use based on the following precedence order:
//  1. The `toolchain` line of the nearest `go.mod` file when run inside a module.
//  2. The `go` line of the nearest `go.mod` file when run inside a module.
//  3. The `toolchain` setting in `.ap/go.yaml` if configured.
//  4. The newest stable release in the embedded versions table.
func ResolveVersion(dir, repoRoot string) (string, error) {
	startDir := dir
	if startDir == "" {
		var err error
		startDir, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("failed to get current working directory: %w", err)
		}
	}

	// 1 & 2: Nearest go.mod inside a module
	goModPath, err := FindNearestGoMod(startDir)
	if err != nil {
		return "", err
	}
	if goModPath != "" {
		toolchainVer, goVer, err := ParseGoMod(goModPath)
		if err != nil {
			return "", fmt.Errorf("failed to parse %s: %w", goModPath, err)
		}
		if toolchainVer != "" {
			return NormalizeVersion(toolchainVer), nil
		}
		if goVer != "" {
			return NormalizeVersion(goVer), nil
		}
	}

	// 3: .ap/go.yaml toolchain setting
	cfg, err := loadGoConfig(startDir, repoRoot)
	if err != nil {
		return "", err
	}
	if cfg != nil && strings.TrimSpace(cfg.Toolchain) != "" {
		return NormalizeVersion(cfg.Toolchain), nil
	}

	// 4: Newest table entry
	latest := LatestGo()
	if latest == nil {
		return "", fmt.Errorf("no Go releases found in versions.yaml")
	}
	return latest.Version, nil
}

// TargetDir returns the current working directory if it lies within repoRoot
// (handling symlinked paths such as /var -> /private/var on macOS) or if
// repoRoot is empty; otherwise it returns repoRoot.
func TargetDir(repoRoot string) string {
	workingDirectory, err := os.Getwd()
	if err != nil || workingDirectory == "" {
		return repoRoot
	}
	if repoRoot == "" {
		return workingDirectory
	}
	within, err := isWithinDirectory(repoRoot, workingDirectory)
	if err != nil || !within {
		return repoRoot
	}
	return workingDirectory
}

// NearestGoVersion returns the go directive value (ignoring any toolchain
// directive) from the nearest go.mod searching upwards from the current
// working directory when it lies within repoRoot (or when repoRoot is empty),
// or from repoRoot otherwise. When repoRoot is non-empty, the search does not
// cross above repoRoot. Returns "" when no matching go.mod or go directive exists.
func NearestGoVersion(repoRoot string) (string, error) {
	startDirectory := repoRoot
	workingDirectory, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("failed to get current working directory: %w", err)
	}
	if repoRoot == "" {
		startDirectory = workingDirectory
	} else {
		within, err := isWithinDirectory(repoRoot, workingDirectory)
		if err != nil {
			return "", err
		}
		if within {
			startDirectory = workingDirectory
		}
	}
	return NearestGoVersionInDir(startDirectory, repoRoot)
}

// NearestGoVersionInDir returns the go directive value (ignoring any toolchain
// directive) from the nearest go.mod searching upwards from startDirectory (or
// using NearestGoVersion when startDirectory is empty). When repoRoot is
// non-empty, the search does not cross above repoRoot. Returns "" when no
// matching go.mod or go directive exists.
func NearestGoVersionInDir(startDirectory, repoRoot string) (string, error) {
	if startDirectory == "" {
		return NearestGoVersion(repoRoot)
	}
	goModPath, err := FindNearestGoMod(startDirectory)
	if err != nil || goModPath == "" {
		return "", err
	}
	if repoRoot != "" {
		within, err := isWithinDirectory(repoRoot, filepath.Dir(goModPath))
		if err != nil {
			return "", err
		}
		if !within {
			return "", nil
		}
	}
	_, goVersion, err := ParseGoMod(goModPath)
	if err != nil {
		return "", fmt.Errorf("failed to parse %s: %w", goModPath, err)
	}
	return goVersion, nil
}

func isWithinDirectory(root, directory string) (bool, error) {
	canonicalRoot, err := canonicalPath(root)
	if err != nil {
		return false, err
	}
	canonicalDirectory, err := canonicalPath(directory)
	if err != nil {
		return false, err
	}
	if filepath.VolumeName(canonicalRoot) != filepath.VolumeName(canonicalDirectory) {
		return false, nil
	}
	relative, err := filepath.Rel(canonicalRoot, canonicalDirectory)
	if err != nil {
		return false, err
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))), nil
}

func canonicalPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		if os.IsNotExist(err) {
			return absolute, nil
		}
		return "", err
	}
	return resolved, nil
}

// FindNearestGoMod searches upwards from startDir for the nearest go.mod file.
// Returns the absolute path to go.mod, or "" if not found.
func FindNearestGoMod(startDir string) (string, error) {
	absDir, err := filepath.Abs(startDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve absolute path for %s: %w", startDir, err)
	}

	dir := absDir
	for {
		modPath := filepath.Join(dir, "go.mod")
		fi, err := os.Stat(modPath)
		if err == nil && !fi.IsDir() {
			return modPath, nil
		}
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to stat %s: %w", modPath, err)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", nil
}

// ParseGoMod reads a go.mod file and returns its toolchain and go version directives using modfile.ParseLax.
func ParseGoMod(path string) (toolchainVer, goVer string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}

	f, err := modfile.ParseLax(path, data, nil)
	if err != nil {
		return "", "", fmt.Errorf("error parsing %s: %w", path, err)
	}

	if f.Toolchain != nil {
		toolchainVer = f.Toolchain.Name
	} else if f.Syntax != nil {
		for _, stmt := range f.Syntax.Stmt {
			if line, ok := stmt.(*modfile.Line); ok && len(line.Token) >= 2 {
				if line.Token[0] == "toolchain" {
					toolchainVer = line.Token[1]
					break
				}
			}
		}
	}
	if f.Go != nil {
		goVer = f.Go.Version
	}

	return toolchainVer, goVer, nil
}

func loadGoConfig(startDir, repoRoot string) (*config.Config, error) {
	target := startDir
	if target == "" {
		target = repoRoot
	}
	root := repoRoot
	if root == "" {
		root = target
	}
	if root == "" {
		return nil, nil
	}
	return config.Effective(root, target)
}
