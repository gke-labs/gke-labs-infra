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

// Package tool manages external developer tools (docker, kind, protoc) used by ap.
//
// Working Directory Invariant:
// Tool invocations run in the caller's working directory, always; ap locates .ap/
// config by walking up from cwd but never changes into it. The only place a directory
// is chosen for a tool is when ap itself orchestrates a task (e.g. go mod tidy per module,
// docker build per image), and that is set on that task's exec.Cmd, not on the pass-through path.
package tool

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/buildctl"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/docker"
	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/govulncheck"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/helm"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/kind"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/kubectl"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/kustomize"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tool/protoc"
)

// Invocation represents the prepared execution parameters for a tool.
type Invocation struct {
	Binary string
	Args   []string
	Env    []string
}

// RunOptions specifies options when running a tool via Run.
type RunOptions struct {
	RepoRoot string
	Args     []string
	DryRun   bool
	Stdout   io.Writer
	Stderr   io.Writer
	Stdin    io.Reader
}

// Tool represents a managed external tool.
type Tool struct {
	Name       string
	Short      string
	UpdateFlag string
	UpdateDesc string

	// ResolveVersion returns a deterministic version descriptor for the tool
	// in repoRoot without downloading or installing binaries.
	ResolveVersion func(repoRoot string) (string, error)

	// Ensure downloads/caches the tool binary if needed and returns the binary path.
	Ensure func(ctx context.Context, repoRoot string) (string, error)

	// Prepare builds the Invocation for running the tool with the given args.
	Prepare func(ctx context.Context, repoRoot string, args []string) (*Invocation, error)

	// PrepareInDir optionally builds the Invocation for running the tool scoped to targetDir within repoRoot.
	PrepareInDir func(ctx context.Context, repoRoot, targetDir string, args []string) (*Invocation, error)

	// Update updates baked-in release versions and checksums in versions.yaml.
	Update func(ctx context.Context, repoRoot string) error
}

// Run executes the tool as a child process using the provided options.
func (t *Tool) Run(ctx context.Context, opt RunOptions) error {
	inv, err := t.Prepare(ctx, opt.RepoRoot, opt.Args)
	if err != nil {
		return err
	}
	if opt.DryRun {
		stdout := opt.Stdout
		if stdout == nil {
			stdout = os.Stdout
		}
		_, err := fmt.Fprintf(stdout, "[dry-run] %s %s\n", inv.Binary, strings.Join(inv.Args, " "))
		return err
	}
	cmd := exec.CommandContext(ctx, inv.Binary, inv.Args...)
	cmd.Env = inv.Env
	cmd.Stdout = opt.Stdout
	cmd.Stderr = opt.Stderr
	cmd.Stdin = opt.Stdin
	return cmd.Run()
}

// Exec executes the tool pass-through using syscall.Exec on Unix or mirroring as child process on Windows.
func (t *Tool) Exec(ctx context.Context, repoRoot string, args []string) error {
	inv, err := t.Prepare(ctx, repoRoot, args)
	if err != nil {
		return err
	}
	return ExecProcess(inv)
}

func loadToolConfig[T any](repoRoot string, load func(string) (*T, error), defaultFn func() (*T, error)) (*T, error) {
	target := repoRoot
	if target == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		target = wd
	}
	cfg, err := load(target)
	if err != nil {
		return nil, err
	}
	if cfg != nil {
		return cfg, nil
	}
	return defaultFn()
}

func loadDockerConfig(repoRoot string) (*docker.Config, error) {
	cfg, err := docker.LoadConfig(repoRoot)
	if err != nil || cfg != nil {
		return cfg, err
	}
	goVersion, err := gotool.NearestGoVersion(repoRoot)
	if err != nil {
		return nil, err
	}
	return docker.DefaultConfig(goVersion), nil
}

func loadProtocConfig(repoRoot string) (*protoc.Config, error) {
	cfg, err := loadToolConfig(repoRoot, protoc.LoadConfig, func() (*protoc.Config, error) {
		return protoc.DefaultConfig(), nil
	})
	if err != nil {
		return nil, err
	}
	if cfg.Protoc == "" || cfg.Protoc == "latest" {
		goVersion, err := gotool.NearestGoVersion(repoRoot)
		if err != nil {
			return nil, err
		}
		if release := protoc.Latest(goVersion); release != nil {
			cfg.Protoc = release.Version
		}
	}
	return cfg, nil
}

func resolveProtocVersion(repoRoot string) (string, error) {
	cfg, err := loadProtocConfig(repoRoot)
	if err != nil {
		return "", err
	}
	goVersion, err := gotool.NearestGoVersion(repoRoot)
	if err != nil {
		return "", err
	}
	return protoc.ResolveVersions(cfg, goVersion), nil
}

var registry = []*Tool{
	{
		Name:       "docker",
		Short:      "Run docker with pinned binary and buildx plugin",
		UpdateFlag: "docker",
		UpdateDesc: "Update Docker versions in ap/pkg/tool/docker/versions.yaml",
		ResolveVersion: func(repoRoot string) (string, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return "", err
			}
			return cfg.Docker, nil
		},
		Ensure: func(ctx context.Context, repoRoot string) (string, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return "", err
			}
			return docker.EnsureDocker(ctx, cfg.Docker)
		},
		Prepare: func(ctx context.Context, repoRoot string, args []string) (*Invocation, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return nil, err
			}
			if len(args) > 0 && args[0] == "buildx" {
				buildxBin, err := docker.EnsureDockerBuildx(ctx, cfg.Buildx)
				if err != nil {
					return nil, fmt.Errorf("failed to prepare docker-buildx: %w", err)
				}
				return &Invocation{
					Binary: buildxBin,
					Args:   args[1:],
					Env:    fileutils.PrependPath(os.Environ(), filepath.Dir(buildxBin)),
				}, nil
			}
			dockerBin, err := docker.EnsureDocker(ctx, cfg.Docker)
			if err != nil {
				return nil, fmt.Errorf("failed to prepare docker: %w", err)
			}
			return &Invocation{
				Binary: dockerBin,
				Args:   args,
				Env:    fileutils.PrependPath(os.Environ(), filepath.Dir(dockerBin)),
			}, nil
		},
		Update: func(ctx context.Context, repoRoot string) error {
			return docker.Update(ctx, repoRoot, docker.UpdateOptions{Docker: true, Buildx: false})
		},
	},
	{
		Name:       "docker-buildx",
		Short:      "Run docker-buildx with pinned binary",
		UpdateFlag: "buildx",
		UpdateDesc: "Update Docker Buildx versions in ap/pkg/tool/docker/versions.yaml",
		ResolveVersion: func(repoRoot string) (string, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return "", err
			}
			return cfg.Buildx, nil
		},
		Ensure: func(ctx context.Context, repoRoot string) (string, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return "", err
			}
			return docker.EnsureDockerBuildx(ctx, cfg.Buildx)
		},
		Prepare: func(ctx context.Context, repoRoot string, args []string) (*Invocation, error) {
			cfg, err := loadDockerConfig(repoRoot)
			if err != nil {
				return nil, err
			}
			buildxBin, err := docker.EnsureDockerBuildx(ctx, cfg.Buildx)
			if err != nil {
				return nil, fmt.Errorf("failed to prepare docker-buildx: %w", err)
			}
			return &Invocation{
				Binary: buildxBin,
				Args:   args,
				Env:    fileutils.PrependPath(os.Environ(), filepath.Dir(buildxBin)),
			}, nil
		},
		Update: func(ctx context.Context, repoRoot string) error {
			return docker.Update(ctx, repoRoot, docker.UpdateOptions{Docker: false, Buildx: true})
		},
	},
	NewTool(buildctl.Spec),
	NewTool(helm.Spec),
	NewTool(kind.Spec),
	NewTool(kubectl.Spec),
	NewTool(kustomize.Spec),
	{
		Name:           "protoc",
		Short:          "Run protoc with pinned binary and language plugins",
		UpdateFlag:     "protoc",
		UpdateDesc:     "Update protoc and plugin versions in ap/pkg/tool/protoc/versions.yaml",
		ResolveVersion: resolveProtocVersion,
		Ensure: func(ctx context.Context, repoRoot string) (string, error) {
			cfg, err := loadProtocConfig(repoRoot)
			if err != nil {
				return "", err
			}
			binPath, _, err := protoc.EnsureProtoc(ctx, cfg.Protoc)
			return binPath, err
		},
		Prepare: func(ctx context.Context, repoRoot string, args []string) (*Invocation, error) {
			cfg, err := loadProtocConfig(repoRoot)
			if err != nil {
				return nil, err
			}
			env, err := protoc.PrepareProtoc(ctx, cfg, repoRoot, args)
			if err != nil {
				return nil, err
			}
			finalArgs := make([]string, 0, len(args)+2)
			finalArgs = append(finalArgs, args...)

			hasUserInclude := false
			hasInclude := false
			for _, arg := range args {
				if strings.HasPrefix(arg, "-I") || strings.HasPrefix(arg, "--proto_path") {
					hasUserInclude = true
				}
				if arg == "-I"+env.IncludeDir || arg == env.IncludeDir {
					hasInclude = true
				}
			}
			if !hasUserInclude {
				finalArgs = append(finalArgs, "-I.")
			}
			if !hasInclude && env.IncludeDir != "" {
				finalArgs = append(finalArgs, "-I"+env.IncludeDir)
			}
			return &Invocation{
				Binary: env.ProtocBin,
				Args:   finalArgs,
				Env:    env.Env,
			}, nil
		},
		Update: func(ctx context.Context, repoRoot string) error {
			return protoc.Update(ctx, repoRoot)
		},
	},
	{
		Name:       "go",
		Short:      "Run go with pinned toolchain",
		UpdateFlag: "go",
		UpdateDesc: "Update Go versions in ap/pkg/tool/go/versions.yaml",
		ResolveVersion: func(repoRoot string) (string, error) {
			return gotool.ResolveVersion(repoRoot, repoRoot)
		},
		Ensure: func(ctx context.Context, repoRoot string) (string, error) {
			return gotool.EnsureGoForRepo(ctx, repoRoot)
		},
		Prepare: func(ctx context.Context, repoRoot string, args []string) (*Invocation, error) {
			version, err := gotool.ResolveVersion(gotool.TargetDir(repoRoot), repoRoot)
			if err != nil {
				return nil, err
			}
			goBin, err := gotool.EnsureGo(ctx, version)
			if err != nil {
				return nil, fmt.Errorf("failed to prepare go: %w", err)
			}
			return &Invocation{
				Binary: goBin,
				Args:   args,
				Env:    gotool.Env(os.Environ(), goBin),
			}, nil
		},
		Update: func(ctx context.Context, repoRoot string) error {
			return gotool.Update(ctx, repoRoot)
		},
	},
	{
		Name:       "govulncheck",
		Short:      "Run govulncheck with pinned binary",
		UpdateFlag: "govulncheck",
		UpdateDesc: "Update govulncheck versions in ap/pkg/tool/govulncheck/versions.yaml",
		ResolveVersion: func(repoRoot string) (string, error) {
			return govulncheck.ResolveVersion(repoRoot, repoRoot)
		},
		Ensure: func(ctx context.Context, repoRoot string) (string, error) {
			installed, err := govulncheck.EnsureForDir(ctx, repoRoot, gotool.TargetDir(repoRoot))
			if err != nil {
				return "", err
			}
			return installed.Binary, nil
		},
		Prepare: func(ctx context.Context, repoRoot string, args []string) (*Invocation, error) {
			return prepareGovulncheck(ctx, repoRoot, gotool.TargetDir(repoRoot), args)
		},
		PrepareInDir: prepareGovulncheck,
		Update: func(ctx context.Context, repoRoot string) error {
			return govulncheck.Update(ctx, repoRoot)
		},
	},
}

func prepareGovulncheck(ctx context.Context, repoRoot, targetDir string, args []string) (*Invocation, error) {
	installed, err := govulncheck.EnsureForDir(ctx, repoRoot, targetDir)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare govulncheck: %w", err)
	}
	baseEnv := fileutils.PrependPath(os.Environ(), filepath.Dir(installed.Binary))
	return &Invocation{
		Binary: installed.Binary,
		Args:   args,
		Env:    gotool.Env(baseEnv, installed.GoBinary),
	}, nil
}

// All returns a slice of all registered tools in the registry.
func All() []*Tool {
	res := make([]*Tool, len(registry))
	copy(res, registry)
	return res
}

// Lookup finds a tool by its exact registered name.
func Lookup(name string) (*Tool, bool) {
	for _, t := range registry {
		if t.Name == name {
			return t, true
		}
	}
	return nil, false
}

// Resolve resolves a tool from an argv[0] path, stripping directories and .exe suffix.
func Resolve(argv0 string) (*Tool, bool) {
	base := filepath.Base(argv0)
	if idx := strings.LastIndex(base, "\\"); idx != -1 {
		base = base[idx+1:]
	}
	base = strings.TrimSuffix(base, ".exe")
	return Lookup(base)
}

// FindRoots attempts to discover the repository root from current working directory.
func FindRoots() (string, error) {
	startDir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	dir := startDir
	for {
		hasGit, err := fileutils.FileExists(filepath.Join(dir, ".git"))
		if err != nil {
			return "", err
		}
		if hasGit {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", fmt.Errorf("could not find git repository root (starting at %s)", startDir)
}

// FindRepoRoot attempts to discover the closest repo root for tool configuration.
func FindRepoRoot() string {
	repoRoot, err := FindRoots()
	if err != nil {
		return ""
	}
	return repoRoot
}

// FindRepoRootFromPath discovers the repository root by walking up from the given file or directory path
// until .git is found. It does not check environment variables or cwd.
func FindRepoRootFromPath(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("failed to stat %q: %w", path, err)
	}
	dir := path
	if !fi.IsDir() {
		dir = filepath.Dir(path)
	}
	for {
		hasGit, err := fileutils.FileExists(filepath.Join(dir, ".git"))
		if err != nil {
			return "", err
		}
		if hasGit {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("could not find git repository root for %q (walked up from %q)", path, dir)
}
