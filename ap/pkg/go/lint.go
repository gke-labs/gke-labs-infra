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

package golang

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/baseline"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/fileset"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/walker"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/config"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/sourcetree"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tasks"
	gotool "github.com/gke-labs/gke-labs-infra/ap/pkg/tool/go"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"
)

// GoVetTask represents a task to run go vet.
type GoVetTask struct {
	Dir string
}

func (t *GoVetTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	scoped.Log(ctx).Info("running go vet", "dir", t.Dir)
	if _, err := scope.RunCommand(ctx, tasks.Command{
		Program: "go",
		Args:    []string{"vet", "./..."},
		Dir:     t.Dir,
	}); err != nil {
		return fmt.Errorf("go vet failed in %s: %w", t.Dir, err)
	}
	return nil
}

func (t *GoVetTask) GetName() string {
	return "go-vet"
}

func (t *GoVetTask) GetChildren() []tasks.Task {
	return nil
}

// GovulncheckTask represents a task to run govulncheck.
type GovulncheckTask struct {
	Dir string
}

func (t *GovulncheckTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	scoped.Log(ctx).Info("running govulncheck", "dir", t.Dir)
	invocation, err := scope.PrepareTool(ctx, "govulncheck", t.Dir, []string{"./..."})
	if err != nil {
		return fmt.Errorf("preparing govulncheck in %s: %w", t.Dir, err)
	}
	if _, err := scope.RunCommand(ctx, tasks.Command{
		Program: invocation.Binary,
		Args:    invocation.Args,
		Dir:     t.Dir,
		FullEnv: invocation.Env,
	}); err != nil {
		return fmt.Errorf("govulncheck failed in %s: %w", t.Dir, err)
	}
	return nil
}

func (t *GovulncheckTask) GetName() string {
	return "govulncheck"
}

func (t *GovulncheckTask) GetChildren() []tasks.Task {
	return nil
}

// GoTidyTask represents a task to verify go.mod and go.sum are tidy using go mod tidy -diff.
type GoTidyTask struct {
	Dir string
}

func (t *GoTidyTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	scoped.Log(ctx).Debug("running go mod tidy -diff", "dir", t.Dir)
	if _, err := scope.RunCommand(ctx, tasks.Command{
		Program: "go",
		Args:    []string{"mod", "tidy", "-diff"},
		Dir:     t.Dir,
		Env:     []string{"GOWORK=off"},
	}); err != nil {
		return fmt.Errorf("go.mod/go.sum in %s are not tidy; run \"ap format\"", t.Dir)
	}
	return nil
}

func (t *GoTidyTask) GetName() string {
	return "go-mod-tidy"
}

func (t *GoTidyTask) GetChildren() []tasks.Task {
	return nil
}

// AnalyzersTask represents a task to run enabled code style analyzers in-process.
type AnalyzersTask struct {
	Dir          string
	RepoRoot     string
	Analyzers    []*analysis.Analyzer
	Enabled      map[string]codestyle.Mode
	Policies     map[string]fileset.Policy
	Settings     map[string]*config.AnalyzerConfig
	GOOS         []string
	HostGOOS     string
	LoadCount    int
	BaselinePath string
}

// SkipGenerated reports whether skipGenerated is enabled for the named analyzer.
func (t *AnalyzersTask) SkipGenerated(name string) bool {
	if p, ok := t.Policies[name]; ok {
		return p.SkipGenerated
	}
	return false
}

// SkipTests reports whether skipTests is enabled for the named analyzer.
func (t *AnalyzersTask) SkipTests(name string) bool {
	if p, ok := t.Policies[name]; ok {
		return p.SkipTests
	}
	return false
}

// Packages returns any packages configured for the named analyzer.
func (t *AnalyzersTask) Packages(name string) []string {
	if settings := t.Settings[name]; settings != nil {
		return settings.Packages
	}
	return nil
}

// Types returns any types configured for the named analyzer.
func (t *AnalyzersTask) Types(name string) []string {
	if settings := t.Settings[name]; settings != nil {
		return settings.Types
	}
	return nil
}

func (t *AnalyzersTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	scoped.Log(ctx).Info("running analyzers", "dir", t.Dir)

	if len(t.Analyzers) == 0 {
		return nil
	}

	targetGOOSList := t.GOOS
	if len(targetGOOSList) == 0 {
		host := t.HostGOOS
		if host == "" {
			host = runtime.GOOS
		}
		targetGOOSList = []string{host}
	}

	type diagKey struct {
		pos     token.Position
		end     token.Position
		name    string
		message string
	}
	seen := make(map[diagKey]bool)
	seenFindings := make(map[string]bool)
	findingsByAnalyzer := make(map[string][]baseline.Finding)

	allCheckedFiles := make(map[string]bool)
	var actionErrors []error

	for _, targetGOOS := range targetGOOSList {
		cfg := &packages.Config{
			Context: ctx,
			Mode:    packages.LoadAllSyntax | packages.NeedModule,
			Dir:     t.Dir,
			Tests:   true,
		}
		if targetGOOS != runtime.GOOS {
			cfg.Env = append(os.Environ(), "GOOS="+targetGOOS)
		}

		t.LoadCount++
		pkgs, err := packages.Load(cfg, "./...")
		if err != nil {
			return fmt.Errorf("failed to load packages in %s: %w", t.Dir, err)
		}
		if len(pkgs) == 0 {
			continue
		}

		var pkgErrors int
		for _, pkg := range pkgs {
			for _, err := range pkg.Errors {
				if _, writeErr := fmt.Fprintln(scope.Stderr(), err); writeErr != nil {
					scoped.Log(ctx).Fine("failed to write package error", "error", writeErr)
				}
				pkgErrors++
			}
		}
		if pkgErrors > 0 {
			return fmt.Errorf("failed to load packages in %s: %d error(s)", t.Dir, pkgErrors)
		}

		for _, pkg := range pkgs {
			for _, file := range pkg.Syntax {
				pos := pkg.Fset.Position(file.Pos())
				allCheckedFiles[filepath.ToSlash(pos.Filename)] = true
				if t.RepoRoot != "" {
					allCheckedFiles[relPath(t.RepoRoot, pos.Filename)] = true
				}
				if t.Dir != "" {
					allCheckedFiles[relPath(t.Dir, pos.Filename)] = true
				}
			}
		}

		graph, err := checker.Analyze(t.Analyzers, pkgs, nil)
		if err != nil {
			return fmt.Errorf("analyzers failed in %s: %w", t.Dir, err)
		}

		for _, act := range graph.Roots {
			if act.Err != nil {
				actionErrors = append(actionErrors, fmt.Errorf("%s: %w", act.Analyzer.Name, act.Err))
				continue
			}
			if !act.IsRoot {
				continue
			}
			if fList, ok := act.Result.([]baseline.Finding); ok {
				for _, f := range fList {
					k := f.Key()
					if seenFindings[k] {
						continue
					}
					seenFindings[k] = true
					findingsByAnalyzer[act.Analyzer.Name] = append(findingsByAnalyzer[act.Analyzer.Name], f)
				}
				continue
			}
			for _, diag := range act.Diagnostics {
				posn := act.Package.Fset.Position(diag.Pos)
				end := act.Package.Fset.Position(diag.End)
				k := diagKey{pos: posn, end: end, name: act.Analyzer.Name, message: diag.Message}
				if seen[k] {
					continue
				}
				seen[k] = true

				var enclosingFunc string
				for _, file := range act.Package.Syntax {
					if act.Package.Fset.Position(file.Pos()).Filename == posn.Filename {
						enclosingFunc = baseline.FindEnclosingFunc(file, act.Package.Fset, diag.Pos)
						break
					}
				}
				if enclosingFunc == "" {
					enclosingFunc = "<init>"
				}

				var related []baseline.RelatedInfo
				for _, rel := range diag.Related {
					related = append(related, baseline.RelatedInfo{
						Pos:     act.Package.Fset.Position(rel.Pos),
						Message: rel.Message,
					})
				}

				findingsByAnalyzer[act.Analyzer.Name] = append(findingsByAnalyzer[act.Analyzer.Name], baseline.Finding{
					Pos:           posn,
					EnclosingFunc: enclosingFunc,
					Detail:        diag.Message,
					Message:       diag.Message,
					Related:       related,
				})
			}
		}
	}

	var errs []error
	for _, a := range t.Analyzers {
		findings := findingsByAnalyzer[a.Name]

		configured := ""
		if lc := t.Settings[a.Name]; lc != nil {
			configured = lc.GetBaseline()
		}
		if configured == "" && (len(t.Analyzers) == 1 || a.Name == "droppederrors") {
			configured = t.BaselinePath
		}

		mode := string(t.Enabled[a.Name])
		_, err := baseline.Apply(ctx, findings, baseline.ApplyOptions{
			Name:            a.Name,
			RepoRoot:        t.RepoRoot,
			Dir:             t.Dir,
			ConfiguredPath:  configured,
			WriteBaseline:   scope.WriteBaseline(),
			AllCheckedFiles: allCheckedFiles,
			Mode:            mode,
			Stdout:          scope.Stdout(),
			Stderr:          scope.Stderr(),
		})
		if err != nil {
			errs = append(errs, err)
		}
	}

	errs = append(errs, actionErrors...)
	return errors.Join(errs...)
}

func relPath(base, target string) string {
	if base == "" {
		return filepath.ToSlash(target)
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return filepath.ToSlash(target)
	}
	return filepath.ToSlash(rel)
}

func (t *AnalyzersTask) GetName() string {
	return "analyzers"
}

func (t *AnalyzersTask) GetChildren() []tasks.Task {
	return nil
}

func determineTargetGOOS(r *sourcetree.SourceTree, dir string, skipGlobs []string, hostGOOS string) ([]string, error) {
	if hostGOOS == "" {
		hostGOOS = runtime.GOOS
	}
	referenced := make(map[string]bool)

	var ignoreList *walker.IgnoreList
	if len(skipGlobs) > 0 {
		var err error
		ignoreList, err = walker.NewIgnoreList(skipGlobs)
		if err != nil {
			return nil, fmt.Errorf("building ignore list: %w", err)
		}
	}

	view := r.Under(dir)
	for _, f := range view.Files() {
		if !strings.HasSuffix(f.Name, ".go") {
			continue
		}
		if f.Module() != dir && f.Module() != "" {
			continue
		}
		if fileset.IsVendored(f.RelPath) || fileset.IsVendored(f.Path) {
			continue
		}
		if ignoreList != nil && ignoreList.ShouldIgnore(f.RelPath, false) {
			continue
		}
		for _, goos := range f.ReferencedGOOS() {
			if goos != hostGOOS {
				referenced[goos] = true
			}
		}
	}

	res := []string{hostGOOS}
	if len(referenced) > 0 {
		var nonHost []string
		for osTag := range referenced {
			nonHost = append(nonHost, osTag)
		}
		sort.Strings(nonHost)
		res = append(res, nonHost...)
	}
	return res, nil
}

// LintTasks returns a task group for running go linting in discovered modules.
func LintTasks(r *sourcetree.SourceTree, root string) (tasks.Task, error) {
	repoRoot := r.RepoRoot()
	if repoRoot == "" {
		repoRoot = root
	}
	repoTree := r.RepoTree()
	if repoTree == nil {
		repoTree = r
	}

	lintersDir := filepath.Join(repoRoot, "dev", "linters")
	hasLocalLinters := repoTree.FileExists(filepath.Join(lintersDir, "main.go"))
	var localBinary *localLintersBinary

	modules := r.Under(root).Modules()

	var moduleTasks []tasks.Task
	for _, dir := range modules {
		cfg, err := config.Effective(repoRoot, dir)
		if err != nil {
			return nil, err
		}

		hasGo, err := hasGoFiles(r, dir)
		if err != nil {
			return nil, fmt.Errorf("failed to check for Go files in %s: %w", dir, err)
		}
		if !hasGo {
			continue
		}

		goModPath := filepath.Join(dir, "go.mod")
		_, goVersion, err := gotool.ParseGoMod(goModPath)
		if err != nil {
			return nil, fmt.Errorf("parsing %s: %w", goModPath, err)
		}

		modGroup := &tasks.Group{
			Name:            fmt.Sprintf("go-lint-%s", filepath.Base(dir)),
			ContinueOnError: true,
		}

		if cfg.IsGovetEnabled() {
			modGroup.Tasks = append(modGroup.Tasks, &GoVetTask{Dir: dir})
		}
		if cfg.IsGovulncheckEnabled() {
			modGroup.Tasks = append(modGroup.Tasks, &GovulncheckTask{Dir: dir})
		}
		if cfg.IsTidyEnabled() {
			modGroup.Tasks = append(modGroup.Tasks, &GoTidyTask{Dir: dir})
		}

		var targetGOOS []string
		if explicitGOOS := cfg.LintGOOS(); len(explicitGOOS) > 0 {
			targetGOOS = explicitGOOS
		} else {
			targetGOOS, err = determineTargetGOOS(r, dir, cfg.Skip, runtime.GOOS)
			if err != nil {
				return nil, fmt.Errorf("determining target GOOS for %s: %w", dir, err)
			}
		}

		analyzersTask := &AnalyzersTask{
			Dir:      dir,
			RepoRoot: root,
			Enabled:  make(map[string]codestyle.Mode),
			Policies: make(map[string]fileset.Policy),
			Settings: make(map[string]*config.AnalyzerConfig),
			GOOS:     targetGOOS,
		}

		for _, reg := range codestyle.Analyzers {
			mode := reg.ResolveMode(cfg, goVersion)
			if mode == codestyle.ModeIgnore {
				continue
			}
			analyzersTask.Enabled[reg.Name] = mode

			skipGen := reg.ResolveSkipGenerated(cfg)
			skipTests := reg.ResolveSkipTests(cfg)
			policy, err := fileset.NewPolicy(skipGen, skipTests, cfg.Skip, root)
			if err != nil {
				return nil, fmt.Errorf("creating policy for %s: %w", reg.Name, err)
			}
			analyzersTask.Policies[reg.Name] = policy
			analyzersTask.Settings[reg.Name] = cfg.Linter(reg.ConfigKey())

			if reg.New != nil {
				analyzer := reg.New(policy, cfg)
				analyzersTask.Analyzers = append(analyzersTask.Analyzers, analyzer)
			}
		}

		if len(analyzersTask.Analyzers) > 0 {
			modGroup.Tasks = append(modGroup.Tasks, analyzersTask)
		}

		if hasLocalLinters && filepath.Clean(dir) != filepath.Clean(lintersDir) {
			if localBinary == nil {
				localBinary = &localLintersBinary{}
			}
			modGroup.Tasks = append(modGroup.Tasks, &LocalLintersTask{
				Dir:    dir,
				GOOS:   targetGOOS,
				binary: localBinary,
			})
		}

		if len(modGroup.Tasks) > 0 {
			moduleTasks = append(moduleTasks, modGroup)
		}
	}

	if localBinary != nil {
		modulesGroup := &tasks.Group{
			Name:            "go-lint-modules",
			Tasks:           moduleTasks,
			ContinueOnError: true,
			Parallel:        true,
		}
		return &cleanupGroup{
			Group: &tasks.Group{
				Name: "go-lints",
				Tasks: []tasks.Task{
					&BuildLocalLintersTask{Dir: lintersDir, binary: localBinary},
					modulesGroup,
				},
				ContinueOnError: true,
			},
			cleanup: localBinary.cleanup,
		}, nil
	}

	return &tasks.Group{
		Name:            "go-lints",
		Tasks:           moduleTasks,
		ContinueOnError: true,
		Parallel:        true,
	}, nil
}

// Lint runs go vet and govulncheck in discovered modules.
func Lint(ctx context.Context, r *sourcetree.SourceTree, root string) error {
	task, err := LintTasks(r, root)
	if err != nil {
		return err
	}
	return tasks.Run(ctx, tasks.NewTaskContext(root, root, r), []tasks.Task{task}, tasks.RunOptions{})
}

// hasGoFiles returns true if the directory or any of its subdirectories
// (excluding those that are themselves Go modules) contain at least one .go file.
func hasGoFiles(r *sourcetree.SourceTree, root string) (bool, error) {
	return r.Under(root).HasGoFiles(), nil
}
