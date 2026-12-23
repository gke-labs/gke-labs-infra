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
	_ "embed"
	"fmt"
	"sort"
	"strings"

	toolversions "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/versions"
	"gopkg.in/yaml.v3"
)

//go:embed versions.yaml
var embeddedVersionsYAML []byte

var supportedPlatforms = []string{
	"linux-x86_64",
	"linux-aarch_64",
	"osx-x86_64",
	"osx-aarch_64",
	"win64",
}

type versionsData struct {
	Protoc  []toolversions.Release            `yaml:"protoc"`
	Plugins map[string][]toolversions.Release `yaml:"plugins"`
}

func parseVersions(data []byte) (versionsData, error) {
	protocReleases, err := toolversions.Parse(data, "protoc")
	if err != nil {
		return versionsData{}, err
	}
	plugins, err := parsePlugins(data)
	if err != nil {
		return versionsData{}, err
	}
	return versionsData{
		Protoc:  protocReleases,
		Plugins: plugins,
	}, nil
}

func parsePlugins(data []byte) (map[string][]toolversions.Release, error) {
	var raw map[string]yaml.Node
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse yaml: %w", err)
	}
	pluginsNode, ok := raw["plugins"]
	if !ok {
		return nil, nil
	}
	pluginsBytes, err := yaml.Marshal(&pluginsNode)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal plugins section: %w", err)
	}
	var pluginNodes map[string]yaml.Node
	if err := yaml.Unmarshal(pluginsBytes, &pluginNodes); err != nil {
		return nil, fmt.Errorf("failed to decode plugins section: %w", err)
	}
	plugins := make(map[string][]toolversions.Release, len(pluginNodes))
	for name := range pluginNodes {
		releases, err := toolversions.Parse(pluginsBytes, name)
		if err != nil {
			return nil, fmt.Errorf("plugin %q: %w", name, err)
		}
		plugins[name] = releases
	}
	return plugins, nil
}

var parsedVersions = func() versionsData {
	parsed, err := parseVersions(embeddedVersionsYAML)
	if err != nil {
		panic(fmt.Sprintf("failed to parse embedded versions.yaml: %v", err))
	}
	return parsed
}()

// Latest returns the newest protoc release whose MinGoVersion gate is
// satisfied by goVersion (or that is ungated), or nil if empty.
func Latest(goVersion string) *toolversions.Release {
	return toolversions.Latest(parsedVersions.Protoc, goVersion)
}

// Lookup finds a protoc release by version string (with or without 'v' prefix).
func Lookup(version string) (*toolversions.Release, bool) {
	return toolversions.Lookup(parsedVersions.Protoc, version)
}

func (v *versionsData) pluginVersion(name, goVersion string) (string, bool) {
	normalized := name
	if !strings.HasPrefix(normalized, "protoc-gen-") {
		normalized = "protoc-gen-" + normalized
	}
	release := toolversions.Latest(v.Plugins[normalized], goVersion)
	if release == nil {
		return "", false
	}
	return release.Version, true
}

// PluginVersion returns the newest version for a plugin whose MinGoVersion gate
// is satisfied by goVersion (or that is ungated).
func PluginVersion(name, goVersion string) (string, bool) {
	return parsedVersions.pluginVersion(name, goVersion)
}

// ResolveVersions returns a deterministic descriptor of the resolved protoc
// and plugin versions for cfg and goVersion.
func ResolveVersions(cfg *Config, goVersion string) string {
	plugins := make(map[string]string, len(parsedVersions.Plugins)+len(cfg.Plugins))
	for name := range parsedVersions.Plugins {
		if version, ok := parsedVersions.pluginVersion(name, goVersion); ok {
			plugins[name] = version
		}
	}
	for name, version := range cfg.Plugins {
		normalized := normalizePluginName(name)
		if version == "latest" {
			if embedded, ok := parsedVersions.pluginVersion(normalized, goVersion); ok {
				version = embedded
			}
		}
		plugins[normalized] = version
	}
	names := make([]string, 0, len(plugins))
	for name := range plugins {
		names = append(names, name)
	}
	sort.Strings(names)
	var builder strings.Builder
	builder.WriteString(cfg.Protoc)
	for _, name := range names {
		builder.WriteString("," + name + "=" + plugins[name])
	}
	return builder.String()
}
