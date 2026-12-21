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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfig_NonExistent(t *testing.T) {
	tempDir := t.TempDir()

	cfg, err := LoadConfig(tempDir)
	if err != nil {
		t.Fatalf("expected no error for non-existent config, got: %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil config for non-existent config, got: %v", cfg)
	}
}

func TestLoadConfig_Empty(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.Mkdir(apDir, 0755); err != nil {
		t.Fatalf("failed to create .ap directory: %v", err)
	}

	configFile := filepath.Join(apDir, "proto.yaml")
	if err := os.WriteFile(configFile, []byte(""), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := LoadConfig(tempDir)
	if err != nil {
		t.Fatalf("expected no error for empty config, got: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config for empty config")
	}

	if cfg.Protoc != DefaultProtocVersion {
		t.Errorf("expected protoc to be %q, got %q", DefaultProtocVersion, cfg.Protoc)
	}
	if cfg.Plugins != nil {
		t.Errorf("expected plugins to be nil, got %v", cfg.Plugins)
	}
}

func TestLoadConfig_Full(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.Mkdir(apDir, 0755); err != nil {
		t.Fatalf("failed to create .ap directory: %v", err)
	}

	yamlContent := `
protoc: "21.12"
plugins:
  protoc-gen-go: "1.36.12"
  protoc-gen-go-grpc: "v1.6.2"
`
	configFile := filepath.Join(apDir, "proto.yaml")
	if err := os.WriteFile(configFile, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	cfg, err := LoadConfig(tempDir)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}

	if cfg.Protoc != "21.12" {
		t.Errorf("expected protoc to be 21.12, got %q", cfg.Protoc)
	}
	if cfg.Plugins["protoc-gen-go"] != "v1.36.12" {
		t.Errorf("expected protoc-gen-go to be v1.36.12, got %q", cfg.Plugins["protoc-gen-go"])
	}
	if cfg.Plugins["protoc-gen-go-grpc"] != "v1.6.2" {
		t.Errorf("expected protoc-gen-go-grpc to be v1.6.2, got %q", cfg.Plugins["protoc-gen-go-grpc"])
	}
}

func TestLoadConfig_UnknownKey(t *testing.T) {
	tempDir := t.TempDir()
	apDir := filepath.Join(tempDir, ".ap")
	if err := os.Mkdir(apDir, 0755); err != nil {
		t.Fatalf("failed to create .ap directory: %v", err)
	}

	yamlContent := `
protoc: "21.12"
unknown_key: "value"
`
	configFile := filepath.Join(apDir, "proto.yaml")
	if err := os.WriteFile(configFile, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	_, err := LoadConfig(tempDir)
	if err == nil {
		t.Fatal("expected error for unknown key, got nil")
	}
	if !strings.Contains(err.Error(), ".ap/proto.yaml") {
		t.Errorf("expected error to mention .ap/proto.yaml, got: %v", err)
	}
	if !strings.Contains(err.Error(), `"unknown_key"`) {
		t.Errorf("expected error to name unknown key path \"unknown_key\", got: %v", err)
	}
}

func TestLoadConfig_CustomPlugins(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, key, want string
		wantErr               bool
	}{
		{"module@version", "plugins:\n  protoc-gen-foo: example.com/cmd/protoc-gen-foo@v1.0.0\n", "protoc-gen-foo", "example.com/cmd/protoc-gen-foo@v1.0.0", false},
		{"bare module", "plugins:\n  bar: example.com/cmd/protoc-gen-bar\n", "bar", "example.com/cmd/protoc-gen-bar", false},
		{"empty version", "plugins:\n  protoc-gen-foo: example.com/cmd/protoc-gen-foo@\n", "", "", true},
		{"empty module", "plugins:\n  protoc-gen-foo: \"@v1.0.0\"\n", "", "", true},
		{"multiple @", "plugins:\n  protoc-gen-foo: example.com/cmd/protoc-gen-foo@v1@v2\n", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, ".ap"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, ".ap", "proto.yaml"), []byte(tc.yaml), 0644); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(root)
			if (err != nil) != tc.wantErr {
				t.Fatalf("LoadConfig() error = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && cfg.Plugins[tc.key] != tc.want {
				t.Errorf("Plugins[%q] = %q, want %q", tc.key, cfg.Plugins[tc.key], tc.want)
			}
		})
	}
}
