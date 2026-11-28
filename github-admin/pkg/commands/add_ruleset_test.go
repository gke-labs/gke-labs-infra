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

package commands

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/github-admin/pkg/config"
)

func writeDefaultRulesetFixtures(t *testing.T, rulesets ...*config.RepositoryRuleset) string {
	t.Helper()
	dir := t.TempDir()
	for _, ruleset := range rulesets {
		data, err := MarshalYAML(ruleset)
		if err != nil {
			t.Fatalf("MarshalYAML(%s): %v", ruleset.Name, err)
		}
		path := filepath.Join(dir, ruleset.Name+".yaml")
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
	}
	return dir
}

func TestRunAddRuleset_CreateNewFile(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	defaultsDir := writeDefaultRulesetFixtures(t, &config.RepositoryRuleset{
		Name:        "require-pr-reviews",
		Target:      "branch",
		Enforcement: "active",
	})
	reposDir := t.TempDir()

	var out bytes.Buffer
	err := RunAddRuleset(t.Context(), AddRulesetOptions{
		Owner:              "gke-labs",
		Repo:               "my-repo",
		Ruleset:            "require-pr-reviews",
		ReposDir:           reposDir,
		DefaultRulesetsDir: defaultsDir,
		Out:                &out,
	})
	if err != nil {
		t.Fatalf("RunAddRuleset() error = %v", err)
	}

	path := filepath.Join(reposDir, "gke-labs", "my-repo.yaml")
	configs, err := LoadConfigs(path)
	if err != nil {
		t.Fatalf("LoadConfigs() error = %v", err)
	}
	want := []config.RepositoryConfig{
		{
			Owner:           "gke-labs",
			Name:            "my-repo",
			DefaultRulesets: []string{"require-pr-reviews"},
		},
	}
	if !reflect.DeepEqual(configs, want) {
		t.Errorf("LoadConfigs() = %+v, want %+v", configs, want)
	}

	defaults, err := LoadDefaultRulesets(defaultsDir)
	if err != nil {
		t.Fatalf("LoadDefaultRulesets() error = %v", err)
	}
	resolved, err := resolveRulesets(&configs[0], defaults)
	if err != nil {
		t.Fatalf("resolveRulesets() error = %v", err)
	}
	if len(resolved) != 1 || resolved[0].Name != "require-pr-reviews" {
		t.Errorf("resolveRulesets() = %+v, want [require-pr-reviews]", resolved)
	}
}

func TestRunAddRuleset_UpdateExistingFile(t *testing.T) {
	defaultsDir := writeDefaultRulesetFixtures(t,
		&config.RepositoryRuleset{Name: "require-pr-reviews", Target: "branch", Enforcement: "active"},
		&config.RepositoryRuleset{Name: "merge-queue", Target: "branch", Enforcement: "active"},
	)
	reposDir := t.TempDir()

	description := "Example repository"
	homepage := "https://example.com"
	allowAutoMerge := true
	hasWiki := false
	existing := &config.RepositoryConfig{
		Owner:       "gke-labs",
		Name:        "my-repo",
		Description: &description,
		Homepage:    &homepage,
		Topics:      []string{"kubernetes", "gke"},
		Settings: &config.RepositorySettings{
			AllowAutoMerge: &allowAutoMerge,
			HasWiki:        &hasWiki,
		},
		BranchProtection: map[string]*config.BranchProtection{
			"main": {
				RequiredPullRequestReviews: &config.RequiredPullRequestReviews{
					RequireCodeOwnerReviews:      true,
					RequiredApprovingReviewCount: 1,
				},
			},
		},
		DefaultRulesets: []string{"merge-queue"},
		CustomRulesets: []*config.RepositoryRuleset{
			{
				Name:        "required-status-checks",
				Target:      "branch",
				Enforcement: "active",
				Rules: &config.RulesetRules{
					RequiredStatusChecks: &config.RequiredStatusChecks{
						Contexts: []string{"ap-test"},
					},
				},
			},
		},
	}

	path := filepath.Join(reposDir, "gke-labs", "my-repo.yaml")
	if err := writeRepoConfig(path, existing); err != nil {
		t.Fatalf("writeRepoConfig() error = %v", err)
	}

	var out bytes.Buffer
	err := RunAddRuleset(t.Context(), AddRulesetOptions{
		Owner:              "gke-labs",
		Repo:               "my-repo",
		Ruleset:            "require-pr-reviews",
		ReposDir:           reposDir,
		DefaultRulesetsDir: defaultsDir,
		Out:                &out,
	})
	if err != nil {
		t.Fatalf("RunAddRuleset() error = %v", err)
	}

	configs, err := LoadConfigs(path)
	if err != nil {
		t.Fatalf("LoadConfigs() error = %v", err)
	}
	if len(configs) != 1 {
		t.Fatalf("got %d configs, want 1", len(configs))
	}

	want := *existing
	want.DefaultRulesets = []string{"merge-queue", "require-pr-reviews"}
	if !reflect.DeepEqual(configs[0], want) {
		t.Errorf("got %+v, want %+v", configs[0], want)
	}
}

func TestRunAddRuleset_Idempotent(t *testing.T) {
	defaultsDir := writeDefaultRulesetFixtures(t, &config.RepositoryRuleset{
		Name:        "require-pr-reviews",
		Target:      "branch",
		Enforcement: "active",
	})
	reposDir := t.TempDir()

	path := filepath.Join(reposDir, "gke-labs", "my-repo.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	initial, err := MarshalYAML(&config.RepositoryConfig{
		Owner:           "gke-labs",
		Name:            "my-repo",
		DefaultRulesets: []string{"require-pr-reviews"},
	})
	if err != nil {
		t.Fatal(err)
	}
	contentWithComment := append([]byte("# keep this comment\n"), initial...)
	if err := os.WriteFile(path, contentWithComment, 0644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = RunAddRuleset(t.Context(), AddRulesetOptions{
		Owner:              "gke-labs",
		Repo:               "my-repo",
		Ruleset:            "require-pr-reviews",
		ReposDir:           reposDir,
		DefaultRulesetsDir: defaultsDir,
		Out:                &out,
	})
	if err != nil {
		t.Fatalf("RunAddRuleset() error = %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, contentWithComment) {
		t.Errorf("file modified on idempotent run:\ngot:\n%s\nwant:\n%s", got, contentWithComment)
	}
}

func TestRunAddRuleset_UnknownRuleset(t *testing.T) {
	defaultsDir := writeDefaultRulesetFixtures(t, &config.RepositoryRuleset{
		Name:        "require-pr-reviews",
		Target:      "branch",
		Enforcement: "active",
	})
	reposDir := t.TempDir()

	var out bytes.Buffer
	err := RunAddRuleset(t.Context(), AddRulesetOptions{
		Owner:              "gke-labs",
		Repo:               "my-repo",
		Ruleset:            "does-not-exist",
		ReposDir:           reposDir,
		DefaultRulesetsDir: defaultsDir,
		Out:                &out,
	})
	if err == nil || !strings.Contains(err.Error(), "unknown default ruleset") {
		t.Fatalf("got error %v, want error containing %q", err, "unknown default ruleset")
	}

	path := filepath.Join(reposDir, "gke-labs", "my-repo.yaml")
	if _, statErr := os.Stat(path); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("expected %s not to be created, stat err = %v", path, statErr)
	}
}

func TestRunAddRuleset_CustomRulesetCollision(t *testing.T) {
	defaultsDir := writeDefaultRulesetFixtures(t, &config.RepositoryRuleset{
		Name:        "require-pr-reviews",
		Target:      "branch",
		Enforcement: "active",
	})
	reposDir := t.TempDir()

	path := filepath.Join(reposDir, "gke-labs", "my-repo.yaml")
	existing := &config.RepositoryConfig{
		Owner: "gke-labs",
		Name:  "my-repo",
		CustomRulesets: []*config.RepositoryRuleset{
			{
				Name:        "require-pr-reviews",
				Target:      "branch",
				Enforcement: "active",
			},
		},
	}
	if err := writeRepoConfig(path, existing); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = RunAddRuleset(t.Context(), AddRulesetOptions{
		Owner:              "gke-labs",
		Repo:               "my-repo",
		Ruleset:            "require-pr-reviews",
		ReposDir:           reposDir,
		DefaultRulesetsDir: defaultsDir,
		Out:                &out,
	})
	if err == nil || !strings.Contains(err.Error(), "customRulesets") {
		t.Fatalf("got error %v, want error containing %q", err, "customRulesets")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("file modified after collision error:\ngot:\n%s\nwant:\n%s", after, before)
	}
}

func TestBuildAddRulesetCommand(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")

	defaultsDir := writeDefaultRulesetFixtures(t, &config.RepositoryRuleset{
		Name:        "require-pr-reviews",
		Target:      "branch",
		Enforcement: "active",
	})
	reposDir := t.TempDir()

	var out bytes.Buffer
	cmd := BuildAddRulesetCommand()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{
		"--owner", "gke-labs",
		"--repo", "cli-repo",
		"--ruleset", "require-pr-reviews",
		"--repos-dir", reposDir,
		"--default-rulesets", defaultsDir,
	})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}

	path := filepath.Join(reposDir, "gke-labs", "cli-repo.yaml")
	configs, err := LoadConfigs(path)
	if err != nil {
		t.Fatalf("LoadConfigs() error = %v", err)
	}
	want := []config.RepositoryConfig{
		{
			Owner:           "gke-labs",
			Name:            "cli-repo",
			DefaultRulesets: []string{"require-pr-reviews"},
		},
	}
	if !reflect.DeepEqual(configs, want) {
		t.Errorf("LoadConfigs() = %+v, want %+v", configs, want)
	}
}
