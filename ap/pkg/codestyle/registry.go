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

package codestyle

import (
	"go/version"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/any"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/closewriter"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/deferinloop"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/droppederrors"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/fileset"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/protoclone"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/testcontext"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/testonlyimports"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/unused"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/config"
	"golang.org/x/tools/go/analysis"
)

// Mode represents the reporting mode of an analyzer.
type Mode string

const (
	ModeError  Mode = "error"
	ModeWarn   Mode = "warn"
	ModeIgnore Mode = "ignore"
)

// Registered represents a registered analyzer and its defaults.
type Registered struct {
	Analyzer              *analysis.Analyzer
	Name                  string
	ConfigName            string
	DefaultMode           Mode
	DefaultErrorGoVersion string
	DefaultSkipGenerated  bool
	DefaultSkipTests      bool

	New func(policy fileset.Policy, cfg *config.Config) *analysis.Analyzer
}

// ConfigKey returns the configuration key used in Config.Linter.
func (r *Registered) ConfigKey() string {
	if r.ConfigName != "" {
		return r.ConfigName
	}
	return r.Name
}

// Matches reports whether the registered analyzer matches the given name.
func (r *Registered) Matches(name string) bool {
	if strings.EqualFold(r.Name, name) {
		return true
	}
	if r.ConfigName != "" && strings.EqualFold(r.ConfigName, name) {
		return true
	}
	return false
}

// ResolveMode returns the effective mode for this analyzer. An explicit mode in
// cfg takes precedence; otherwise, when DefaultErrorGoVersion and goVersion are
// valid Go versions with goVersion >= DefaultErrorGoVersion, it returns
// ModeError; otherwise it falls back to DefaultMode.
func (r *Registered) ResolveMode(cfg *config.Config, goVersion string) Mode {
	if cfg != nil {
		analyzerConfig := cfg.Linter(r.ConfigKey())
		if mode := analyzerConfig.GetMode(); mode != "" {
			return Mode(mode)
		}
	}
	if r.DefaultErrorGoVersion != "" && goVersion != "" {
		normalizedGoVersion := goVersion
		if !strings.HasPrefix(normalizedGoVersion, "go") {
			normalizedGoVersion = "go" + normalizedGoVersion
		}
		if version.IsValid(normalizedGoVersion) && version.IsValid(r.DefaultErrorGoVersion) && version.Compare(normalizedGoVersion, r.DefaultErrorGoVersion) >= 0 {
			return ModeError
		}
	}
	return r.DefaultMode
}

// ResolveSkipGenerated returns whether generated files should be skipped for this analyzer.
func (r *Registered) ResolveSkipGenerated(cfg *config.Config) bool {
	if cfg == nil {
		return r.DefaultSkipGenerated
	}
	analyzerConfig := cfg.Linter(r.ConfigKey())
	return cfg.ResolveSkipGenerated(analyzerConfig, r.DefaultSkipGenerated)
}

// ResolveSkipTests returns whether test files should be skipped for this analyzer.
func (r *Registered) ResolveSkipTests(cfg *config.Config) bool {
	if cfg == nil {
		return r.DefaultSkipTests
	}
	analyzerConfig := cfg.Linter(r.ConfigKey())
	return cfg.ResolveSkipTests(analyzerConfig, r.DefaultSkipTests)
}

// Analyzers is the central registry of code style analyzers.
var Analyzers = []Registered{
	{
		Name:                 "unused",
		ConfigName:           "unused",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: true,
		DefaultSkipTests:     false,
		New:                  unused.New,
	},
	{
		Name:                 "testcontext",
		ConfigName:           "testcontext",
		DefaultMode:          ModeWarn,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     false,
		New: func(policy fileset.Policy, _ *config.Config) *analysis.Analyzer {
			return testcontext.NewAnalyzer(policy)
		},
	},
	{
		Name:                 "replaceEmptyInterfaceWithAny",
		ConfigName:           "replaceEmptyInterfaceWithAny",
		DefaultMode:          ModeWarn,
		DefaultSkipGenerated: true,
		DefaultSkipTests:     false,
		New: func(policy fileset.Policy, _ *config.Config) *analysis.Analyzer {
			return any.NewAnalyzer(policy)
		},
	},
	{
		Name:                 "testonlyimports",
		ConfigName:           "testOnlyImports",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     false,
		New:                  testonlyimports.New,
	},
	{
		Name:                 "droppederrors",
		ConfigName:           "droppedErrors",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     true,
		New:                  droppederrors.New,
	},
	{
		Name:                 "closewriter",
		ConfigName:           "closeWriter",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     false,
		New:                  closewriter.New,
	},
	{
		Name:                 "deferinloop",
		ConfigName:           "deferInLoop",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     false,
		New: func(policy fileset.Policy, _ *config.Config) *analysis.Analyzer {
			return deferinloop.NewAnalyzer(policy)
		},
	},
	{
		Name:                  "protoclone",
		ConfigName:            "protoClone",
		DefaultMode:           ModeWarn,
		DefaultErrorGoVersion: "go1.27.5",
		DefaultSkipGenerated:  true,
		DefaultSkipTests:      false,
		New: func(policy fileset.Policy, _ *config.Config) *analysis.Analyzer {
			return protoclone.NewAnalyzer(policy)
		},
	},
	{
		Name:                 "portability",
		ConfigName:           "portability",
		DefaultMode:          ModeError,
		DefaultSkipGenerated: false,
		DefaultSkipTests:     false,
	},
}

func init() {
	for _, reg := range Analyzers {
		config.RegisterAnalyzer(reg.ConfigKey())
	}
	config.RegisterAnalyzer("unusedparameters")
}

// Find finds a registered analyzer by name or alias.
func Find(name string) *Registered {
	for i := range Analyzers {
		if Analyzers[i].Matches(name) {
			return &Analyzers[i]
		}
	}
	return nil
}

// PlainAnalyzers returns the analyzers that run via standard multichecker/checker.
func PlainAnalyzers() []*analysis.Analyzer {
	var list []*analysis.Analyzer
	for _, r := range Analyzers {
		if r.New != nil {
			list = append(list, r.New(fileset.Policy{}, nil))
		} else if r.Analyzer != nil {
			list = append(list, r.Analyzer)
		}
	}
	return list
}
