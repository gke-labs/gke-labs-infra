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
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gke-labs/gke-labs-infra/github-admin/pkg/config"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

// AddRulesetOptions holds the configuration for the add-ruleset command.
type AddRulesetOptions struct {
	Owner              string
	Repo               string
	Ruleset            string
	ReposDir           string
	DefaultRulesetsDir string
	Out                io.Writer
}

// InitDefaults sets default values for AddRulesetOptions.
func (o *AddRulesetOptions) InitDefaults() {
	o.ReposDir = DefaultReposDir
	o.DefaultRulesetsDir = DefaultRulesetsDir
}

// BuildAddRulesetCommand constructs the cobra command for add-ruleset.
func BuildAddRulesetCommand() *cobra.Command {
	var options AddRulesetOptions
	options.InitDefaults()

	cmd := &cobra.Command{
		Use:   "add-ruleset",
		Short: "Add a default ruleset to a repository config",
		Long: `Add a named shared ruleset to a repository's local YAML configuration file.

If the repository config file does not exist yet, this command creates a
minimal config with owner, name, and defaultRulesets. It only edits local
files; run "github-admin apply" to push changes to GitHub.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return fmt.Errorf("command does not take positional arguments")
			}
			options.Out = cmd.OutOrStdout()
			return RunAddRuleset(cmd.Context(), options)
		},
	}
	cmd.Flags().StringVar(&options.Owner, "owner", options.Owner, "The github owner (org or user)")
	cmd.Flags().StringVar(&options.Repo, "repo", options.Repo, "The github repo name")
	cmd.Flags().StringVar(&options.Ruleset, "ruleset", options.Ruleset, "Name of the shared default ruleset to add")
	cmd.Flags().StringVar(&options.ReposDir, "repos-dir", options.ReposDir, "Directory holding repository config files")
	cmd.Flags().StringVar(&options.DefaultRulesetsDir, "default-rulesets", options.DefaultRulesetsDir, "Directory holding the shared default rulesets")

	return cmd
}

// RunAddRuleset ensures options.Ruleset is listed in defaultRulesets in the
// repository's local YAML config file.
func RunAddRuleset(_ context.Context, options AddRulesetOptions) error {
	if options.Owner == "" {
		return fmt.Errorf("--owner is required")
	}
	if options.Repo == "" {
		return fmt.Errorf("--repo is required")
	}
	if options.Ruleset == "" {
		return fmt.Errorf("--ruleset is required")
	}
	if options.ReposDir == "" {
		return fmt.Errorf("--repos-dir is required")
	}
	if options.DefaultRulesetsDir == "" {
		return fmt.Errorf("--default-rulesets is required")
	}
	if strings.ContainsAny(options.Owner, "/\\") || options.Owner == "." || options.Owner == ".." {
		return fmt.Errorf("invalid --owner %q", options.Owner)
	}
	if strings.ContainsAny(options.Repo, "/\\") || options.Repo == "." || options.Repo == ".." {
		return fmt.Errorf("invalid --repo %q", options.Repo)
	}

	defaults, err := LoadDefaultRulesets(options.DefaultRulesetsDir)
	if err != nil {
		return err
	}
	if _, ok := defaults[options.Ruleset]; !ok {
		return fmt.Errorf("unknown default ruleset %q (not found in %s)", options.Ruleset, options.DefaultRulesetsDir)
	}

	path := filepath.Join(options.ReposDir, options.Owner, options.Repo+".yaml")
	repoConfig, exists, err := readRepoConfig(path)
	if err != nil {
		return err
	}

	out := newPrinter(options.Out)
	if !exists {
		repoConfig = &config.RepositoryConfig{
			Owner:           options.Owner,
			Name:            options.Repo,
			DefaultRulesets: []string{options.Ruleset},
		}
		if err := writeRepoConfig(path, repoConfig); err != nil {
			return err
		}
		out.Printf("Created %s with default ruleset %q\n", path, options.Ruleset)
		return out.Err()
	}

	if repoConfig.Owner != "" && repoConfig.Owner != options.Owner {
		return fmt.Errorf("config %s has owner %q, expected %q", path, repoConfig.Owner, options.Owner)
	}
	if repoConfig.Name != "" && repoConfig.Name != options.Repo {
		return fmt.Errorf("config %s has name %q, expected %q", path, repoConfig.Name, options.Repo)
	}
	repoConfig.Owner = options.Owner
	repoConfig.Name = options.Repo

	for _, ruleset := range repoConfig.CustomRulesets {
		if ruleset != nil && ruleset.Name == options.Ruleset {
			return fmt.Errorf("repo %s/%s already defines ruleset %q in customRulesets", options.Owner, options.Repo, options.Ruleset)
		}
	}

	if slices.Contains(repoConfig.DefaultRulesets, options.Ruleset) {
		out.Printf("%s already includes default ruleset %q\n", path, options.Ruleset)
		return out.Err()
	}

	repoConfig.DefaultRulesets = append(repoConfig.DefaultRulesets, options.Ruleset)
	if err := writeRepoConfig(path, repoConfig); err != nil {
		return err
	}
	out.Printf("Added default ruleset %q to %s\n", options.Ruleset, path)
	return out.Err()
}

func readRepoConfig(path string) (*config.RepositoryConfig, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to read config file %s: %w", path, err)
	}

	documents := SplitYAML(data)
	if len(documents) == 0 {
		return &config.RepositoryConfig{}, true, nil
	}
	if len(documents) > 1 {
		return nil, true, fmt.Errorf("config file %s contains multiple YAML documents", path)
	}

	repoConfig := &config.RepositoryConfig{}
	if err := yaml.UnmarshalStrict(documents[0], repoConfig); err != nil {
		return nil, true, fmt.Errorf("failed to parse config file %s: %w", path, err)
	}
	return repoConfig, true, nil
}
