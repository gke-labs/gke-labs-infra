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
	"sort"
	"strings"

	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
)

// ProtocEnvironment holds resolved binary paths and environment settings for invoking protoc.
type ProtocEnvironment struct {
	ProtocBin     string
	IncludeDir    string
	PluginBinDirs []string
	Env           []string
}

func normalizePluginName(name string) string {
	if strings.HasPrefix(name, "protoc-gen-") {
		return name
	}
	return "protoc-gen-" + name
}

func parsePluginFlagValue(value string) (pluginName string, explicit bool) {
	if name, _, hasPath := strings.Cut(value, "="); hasPath {
		if name == "" {
			return "", false
		}
		return normalizePluginName(name), true
	}
	if separatorIndex := strings.LastIndexAny(value, `/\`); separatorIndex != -1 {
		basename := value[separatorIndex+1:]
		if basename == "" {
			return "", false
		}
		return normalizePluginName(basename), true
	}
	if value != "" {
		return normalizePluginName(value), false
	}
	return "", false
}

// DetectRequiredPlugins scans pass-through arguments for --<name>_out and --plugin flags.
// It returns a sorted list of required plugin names (e.g. "protoc-gen-go"),
// excluding any plugin given an explicit binary path via --plugin=protoc-gen-<name>=<path>,
// --plugin=<path>, or space-separated --plugin <value>.
func DetectRequiredPlugins(args []string) []string {
	explicitPlugins := make(map[string]bool)
	requiredPlugins := make(map[string]bool)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		flag := strings.TrimPrefix(arg, "--")

		// Case 1: --plugin=<value> or --plugin <value>
		var pluginValue string
		var isPluginFlag bool
		if value, ok := strings.CutPrefix(flag, "plugin="); ok {
			pluginValue = value
			isPluginFlag = true
		} else if flag == "plugin" {
			isPluginFlag = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				pluginValue = args[i]
			}
		}
		if isPluginFlag {
			pluginName, explicit := parsePluginFlagValue(pluginValue)
			if pluginName == "" {
				continue
			}
			if explicit {
				explicitPlugins[pluginName] = true
			} else {
				requiredPlugins[pluginName] = true
			}
			continue
		}

		// Case 2: --<name>_out or --<name>_out=...
		var name string
		if before, ok := strings.CutSuffix(flag, "_out"); ok {
			name = before
		} else if before, _, ok := strings.Cut(flag, "_out="); ok {
			name = before
		}

		if name != "" && !protocBuiltinGenerators[name] {
			requiredPlugins[normalizePluginName(name)] = true
		}
	}

	var plugins []string
	for pluginName := range requiredPlugins {
		if !explicitPlugins[pluginName] {
			plugins = append(plugins, pluginName)
		}
	}

	sort.Strings(plugins)
	return plugins
}

// PrepareProtoc downloads/caches the required protoc and plugins based on config and arguments,
// and sets up an execution environment with plugins in PATH.
func PrepareProtoc(ctx context.Context, cfg *Config, repoRoot string, args []string) (*ProtocEnvironment, error) {
	return prepareProtoc(ctx, cfg, repoRoot, args, &parsedVersions)
}

func prepareProtoc(ctx context.Context, cfg *Config, repoRoot string, args []string, versions *versionsData) (*ProtocEnvironment, error) {
	if cfg == nil {
		cfg = DefaultConfig()
	}

	var goVersion string
	var goVersionLoaded bool
	resolveGoVersion := func() (string, error) {
		if !goVersionLoaded {
			var err error
			goVersion, err = gotool.NearestGoVersion(repoRoot)
			if err != nil {
				return "", err
			}
			goVersionLoaded = true
		}
		return goVersion, nil
	}

	protocVersion := cfg.Protoc
	if protocVersion == "" || protocVersion == "latest" {
		resolvedGoVersion, err := resolveGoVersion()
		if err != nil {
			return nil, err
		}
		if release := toolversions.Latest(versions.Protoc, resolvedGoVersion); release != nil {
			protocVersion = release.Version
		}
	}

	protocBin, includeDir, err := EnsureProtoc(ctx, protocVersion)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare protoc %s: %w", protocVersion, err)
	}

	requiredPlugins := DetectRequiredPlugins(args)
	var pluginBinDirs []string

	for _, pluginName := range requiredPlugins {
		ver := cfg.Plugins[pluginName]
		if ver == "" {
			shortName := strings.TrimPrefix(pluginName, "protoc-gen-")
			ver = cfg.Plugins[shortName]
		}
		spec, err := resolvePluginSpec(pluginName, ver, cfg.Plugins)
		if err != nil {
			return nil, fmt.Errorf("failed to prepare plugin %s: %w", pluginName, err)
		}
		ver = spec.version
		if ver == "" || ver == "latest" {
			resolvedGoVersion, err := resolveGoVersion()
			if err != nil {
				return nil, err
			}
			if yamlVer, ok := versions.pluginVersion(pluginName, resolvedGoVersion); ok {
				ver = yamlVer
			} else {
				ver = "latest"
			}
		}

		binDir, err := EnsurePlugin(ctx, pluginName, ver, cfg.Plugins)
		if err != nil {
			return nil, fmt.Errorf("failed to prepare plugin %s: %w", pluginName, err)
		}
		pluginBinDirs = append(pluginBinDirs, binDir)
	}

	var newPath string
	if len(pluginBinDirs) > 0 {
		newPath = strings.Join(pluginBinDirs, string(os.PathListSeparator)) + string(os.PathListSeparator) + os.Getenv("PATH")
	} else {
		newPath = os.Getenv("PATH")
	}

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "PATH=") {
			env = append(env, e)
		}
	}
	env = append(env, "PATH="+newPath)

	return &ProtocEnvironment{
		ProtocBin:     protocBin,
		IncludeDir:    includeDir,
		PluginBinDirs: pluginBinDirs,
		Env:           env,
	}, nil
}
