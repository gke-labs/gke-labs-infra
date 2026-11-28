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

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAPConfig(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}

	content := `
version: "!self"
generate:
  ignoreOrphans:
    - "pkg/sandbox/*.pb.go"
  auditPaths:
    - "pkg/**"
    - "dev/**"
  auditGenerated: true
`
	if err := os.WriteFile(filepath.Join(apDir, "ap.yaml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadAPConfig(tempDir)
	if err != nil {
		t.Fatalf("LoadAPConfig failed: %v", err)
	}
	if cfg == nil {
		t.Fatalf("expected non-nil config")
	}

	if cfg.Version != "!self" {
		t.Errorf("expected version '!self', got %q", cfg.Version)
	}

	if cfg.Generate == nil {
		t.Fatalf("expected Generate config to be non-nil")
	}

	if len(cfg.Generate.IgnoreOrphans) != 1 || cfg.Generate.IgnoreOrphans[0] != "pkg/sandbox/*.pb.go" {
		t.Errorf("unexpected ignoreOrphans: %+v", cfg.Generate.IgnoreOrphans)
	}

	if !cfg.Generate.AuditGenerated {
		t.Errorf("expected AuditGenerated=true, got false")
	}

	if len(cfg.Generate.AuditPaths) != 2 || cfg.Generate.AuditPaths[0] != "pkg/**" || cfg.Generate.AuditPaths[1] != "dev/**" {
		t.Errorf("unexpected auditPaths: %+v", cfg.Generate.AuditPaths)
	}
}

func TestLoadAPConfig_UnknownField(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}

	content := `
version: "!self"
unknownKey: "value"
`
	if err := os.WriteFile(filepath.Join(apDir, "ap.yaml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := LoadAPConfig(tempDir)
	if err == nil {
		t.Fatalf("expected error for unknown key, got nil")
	}
	if !strings.Contains(err.Error(), ".ap/ap.yaml") {
		t.Errorf("expected error to mention .ap/ap.yaml, got %v", err)
	}
	if !strings.Contains(err.Error(), `"unknownKey"`) {
		t.Errorf("expected error to name unknown key path \"unknownKey\", got: %v", err)
	}
}

func TestLoadAPConfig_ValidateVersion(t *testing.T) {
	tests := []struct {
		name    string
		version string
		wantErr bool
	}{
		{name: "empty is valid", version: "", wantErr: false},
		{name: "!self is valid", version: "!self", wantErr: false},
		{name: "latest is valid", version: "latest", wantErr: false},
		{name: "semver v0.1.0 is valid", version: "v0.1.0", wantErr: false},
		{name: "semver v1.2.3 is valid", version: "v1.2.3", wantErr: false},
		{name: "pseudo-version is valid", version: "v0.0.0-20261024111447-4ab120e48572", wantErr: false},
		{name: "missing v prefix is invalid", version: "1.2.3", wantErr: true},
		{name: "arbitrary string is invalid", version: "invalid", wantErr: true},
		{name: "branch name is invalid", version: "main", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &APConfig{Version: tc.version}
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected Validate() to fail for version %q, got nil", tc.version)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected Validate() to succeed for version %q, got: %v", tc.version, err)
			}
		})
	}
}

func TestLoadAPConfig_ValidatePresubmits(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		wantErr  bool
	}{
		{name: "valid globs", patterns: []string{"docs/*", "README.md", "*.md", "pkg/**"}, wantErr: false},
		{name: "empty pattern is invalid", patterns: []string{""}, wantErr: true},
		{name: "shell metacharacters are invalid", patterns: []string{"docs/*;rm -rf"}, wantErr: true},
		{name: "spaces are invalid", patterns: []string{"docs / *"}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &APConfig{
				Presubmits: &PresubmitConfig{
					SkipIfOnlyChanged: tc.patterns,
				},
			}
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected Validate() to fail for patterns %v, got nil", tc.patterns)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected Validate() to succeed for patterns %v, got: %v", tc.patterns, err)
			}
		})
	}
}

func TestLoadAPConfig_NonExistent(t *testing.T) {
	tempDir := t.TempDir()
	cfg, err := LoadAPConfig(tempDir)
	if err != nil {
		t.Fatalf("expected nil error for non-existent config, got: %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil config for non-existent config, got: %+v", cfg)
	}
}

func TestLoadAPConfig_ValidationErrorIncludesPath(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}

	configFile := filepath.Join(apDir, "ap.yaml")

	// 1. Invalid version
	if err := os.WriteFile(configFile, []byte("version: main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadAPConfig(tempDir)
	if err == nil {
		t.Fatalf("expected error for invalid version, got nil")
	}
	if !strings.Contains(err.Error(), configFile) {
		t.Errorf("expected error to contain %s, got: %v", configFile, err)
	}

	// 2. Invalid skipIfOnlyChanged pattern
	badPatternContent := `presubmits:
  skipIfOnlyChanged:
  - "docs/*;rm -rf"
`
	if err := os.WriteFile(configFile, []byte(badPatternContent), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = LoadAPConfig(tempDir)
	if err == nil {
		t.Fatalf("expected error for invalid skip pattern, got nil")
	}
	if !strings.Contains(err.Error(), configFile) {
		t.Errorf("expected error to contain %s, got: %v", configFile, err)
	}
}

func TestLoadAPConfig_TestRace(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}

	content := `
version: "!self"
test:
  race: true
`
	if err := os.WriteFile(filepath.Join(apDir, "ap.yaml"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadAPConfig(tempDir)
	if err != nil {
		t.Fatalf("LoadAPConfig failed: %v", err)
	}
	if cfg == nil {
		t.Fatalf("expected non-nil config")
	}
	if !cfg.Test.Race {
		t.Errorf("expected Test.Race to be true, got false")
	}
}

func TestLoadAPConfig_ValidateTestArchitectures(t *testing.T) {
	tests := []struct {
		name          string
		architectures []string
		wantErr       bool
	}{
		{name: "omitted is valid", architectures: nil, wantErr: false},
		{name: "empty is valid", architectures: []string{}, wantErr: false},
		{name: "single amd64 is valid", architectures: []string{TestArchitectureAMD64}, wantErr: false},
		{name: "single arm64 is valid", architectures: []string{TestArchitectureARM64}, wantErr: false},
		{name: "multi amd64 and arm64 is valid", architectures: []string{TestArchitectureAMD64, TestArchitectureARM64}, wantErr: false},
		{name: "multi arm64 and amd64 is valid", architectures: []string{TestArchitectureARM64, TestArchitectureAMD64}, wantErr: false},
		{name: "unknown architecture riscv64 is invalid", architectures: []string{"riscv64"}, wantErr: true},
		{name: "unknown architecture x86_64 is invalid", architectures: []string{"x86_64"}, wantErr: true},
		{name: "empty string architecture is invalid", architectures: []string{""}, wantErr: true},
		{name: "duplicate amd64 is invalid", architectures: []string{TestArchitectureAMD64, TestArchitectureAMD64}, wantErr: true},
		{name: "duplicate arm64 is invalid", architectures: []string{TestArchitectureARM64, TestArchitectureARM64}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &APConfig{
				Test: TestConfig{
					Architectures: tc.architectures,
				},
			}
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected Validate() to fail for architectures %v, got nil", tc.architectures)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("expected Validate() to succeed for architectures %v, got: %v", tc.architectures, err)
			}
		})
	}
}

func TestLoadAPConfig_TestArchitectures(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.MkdirAll(apDir, 0755); err != nil {
		t.Fatal(err)
	}

	configFile := filepath.Join(apDir, "ap.yaml")
	content := `
version: "!self"
test:
  race: true
  architectures:
    - amd64
    - arm64
`
	if err := os.WriteFile(configFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadAPConfig(tempDir)
	if err != nil {
		t.Fatalf("LoadAPConfig failed: %v", err)
	}
	if cfg == nil {
		t.Fatalf("expected non-nil config")
	}
	if !cfg.Test.Race {
		t.Errorf("expected Test.Race to be true, got false")
	}
	if len(cfg.Test.Architectures) != 2 || cfg.Test.Architectures[0] != TestArchitectureAMD64 || cfg.Test.Architectures[1] != TestArchitectureARM64 {
		t.Errorf("expected Test.Architectures [amd64 arm64], got %v", cfg.Test.Architectures)
	}

	invalidContent := `
test:
  architectures:
    - amd64
    - riscv64
`
	if err := os.WriteFile(configFile, []byte(invalidContent), 0644); err != nil {
		t.Fatal(err)
	}
	_, err = LoadAPConfig(tempDir)
	if err == nil {
		t.Fatalf("expected error for unknown architecture, got nil")
	}
	if !strings.Contains(err.Error(), configFile) {
		t.Errorf("expected error to contain %s, got: %v", configFile, err)
	}
	if !strings.Contains(err.Error(), "riscv64") {
		t.Errorf("expected error to mention unknown architecture riscv64, got: %v", err)
	}
}
