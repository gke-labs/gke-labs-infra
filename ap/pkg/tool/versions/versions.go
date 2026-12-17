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

package versions

import (
	"bytes"
	"errors"
	"fmt"
	"go/version"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Release represents a known tool release and its per-platform asset digests.
// MinGoVersion optionally gates default release selection on the nearest go.mod
// go directive (for example "go1.27.5"); explicit version pins ignore it.
type Release struct {
	Version      string            `yaml:"version"`
	MinGoVersion string            `yaml:"minGoVersion,omitempty"`
	Assets       map[string]string `yaml:"assets,omitempty"`
}

// Parse parses and strictly decodes the given section from YAML data into []Release.
func Parse(data []byte, section string) ([]Release, error) {
	var raw map[string]yaml.Node
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse yaml: %w", err)
	}

	secNode, ok := raw[section]
	if !ok {
		return nil, fmt.Errorf("section %q not found in versions data", section)
	}

	buf, err := yaml.Marshal(&secNode)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal section %q: %w", section, err)
	}

	dec := yaml.NewDecoder(bytes.NewReader(buf))
	dec.KnownFields(true)
	var releases []Release
	if err := dec.Decode(&releases); err != nil {
		return nil, fmt.Errorf("failed to decode releases for section %q: %w", section, err)
	}

	for _, release := range releases {
		if release.MinGoVersion != "" && !version.IsValid(release.MinGoVersion) {
			return nil, fmt.Errorf("release %q in section %q has invalid minGoVersion %q", release.Version, section, release.MinGoVersion)
		}
	}

	return releases, nil
}

// ReadFile reads and parses the given section from a versions.yaml file.
// If the file does not exist, it returns nil, nil.
func ReadFile(path, section string) ([]Release, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	releases, err := Parse(data, section)
	if err != nil {
		return nil, fmt.Errorf("failed to parse existing %s section from %s: %w", section, path, err)
	}
	return releases, nil
}

// Latest returns the newest known release from the slice whose MinGoVersion
// gate is satisfied by goVersion (or that has no MinGoVersion). When goVersion
// is empty or invalid (for example outside a Go module), gated releases are
// skipped and the newest ungated release is returned; if every release is gated
// and none is satisfied, it falls back to the oldest release, or nil if empty.
func Latest(releases []Release, goVersion string) *Release {
	if len(releases) == 0 {
		return nil
	}
	normalized := strings.TrimSpace(goVersion)
	if normalized != "" && !strings.HasPrefix(normalized, "go") {
		normalized = "go" + normalized
	}
	validGo := version.IsValid(normalized)
	for i := range releases {
		gate := releases[i].MinGoVersion
		if gate == "" || (validGo && version.IsValid(gate) && version.Compare(normalized, gate) >= 0) {
			return &releases[i]
		}
	}
	return &releases[len(releases)-1]
}

func normalizeVersion(version string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(version), "go"), "v")
}

// Lookup finds a release by version string (with or without 'v' or 'go' prefix).
func Lookup(releases []Release, version string) (*Release, bool) {
	normalized := normalizeVersion(version)
	for i := range releases {
		if normalizeVersion(releases[i].Version) == normalized {
			return &releases[i], true
		}
	}
	return nil, false
}

// Merge combines existing and incoming releases, matching versions with the
// same normalization as Lookup. Incoming releases replace matching existing
// entries (preserving any existing MinGoVersion when the incoming entry leaves
// it empty) while keeping all other existing releases, sorted newest first.
func Merge(existing, incoming []Release) []Release {
	merged := make([]Release, 0, len(existing)+len(incoming))
	indexByVersion := make(map[string]int, len(existing)+len(incoming))
	for _, list := range [][]Release{existing, incoming} {
		for _, release := range list {
			key := normalizeVersion(release.Version)
			if index, ok := indexByVersion[key]; ok {
				if release.MinGoVersion == "" {
					release.MinGoVersion = merged[index].MinGoVersion
				}
				merged[index] = release
				continue
			}
			indexByVersion[key] = len(merged)
			merged = append(merged, release)
		}
	}
	SortNewestFirst(merged)
	return merged
}

// Compare compares two semantic versions. It returns 1 if a > b, -1 if a < b, and 0 if a == b.
func Compare(a, b string) int {
	parts1 := parseVersionParts(a)
	parts2 := parseVersionParts(b)

	maxLen := len(parts1)
	if len(parts2) > maxLen {
		maxLen = len(parts2)
	}

	for i := 0; i < maxLen; i++ {
		p1 := 0
		if i < len(parts1) {
			p1 = parts1[i]
		}
		p2 := 0
		if i < len(parts2) {
			p2 = parts2[i]
		}
		if p1 != p2 {
			if p1 > p2 {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseVersionParts(v string) []int {
	v = strings.TrimPrefix(v, "go")
	v = strings.TrimPrefix(v, "v")
	if idx := strings.IndexAny(v, "-+"); idx != -1 {
		v = v[:idx]
	}
	rawParts := strings.Split(v, ".")
	var parts []int
	for _, p := range rawParts {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		parts = append(parts, n)
	}
	return parts
}

// SortNewestFirst sorts releases by version, newest first.
func SortNewestFirst(releases []Release) {
	sort.SliceStable(releases, func(i, j int) bool {
		if order := Compare(releases[i].Version, releases[j].Version); order != 0 {
			return order > 0
		}
		return releases[i].Version > releases[j].Version
	})
}
