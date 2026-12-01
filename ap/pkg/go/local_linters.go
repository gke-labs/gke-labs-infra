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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/scoped"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/tasks"
)

type localLintersBinary struct {
	tempDir string
	path    string
	err     error
}

func (b *localLintersBinary) cleanup(ctx context.Context) {
	if b.tempDir == "" {
		return
	}
	if err := os.RemoveAll(b.tempDir); err != nil {
		scoped.Log(ctx).Warn("failed to remove temporary local linters directory", "dir", b.tempDir, "error", err)
	}
}

type cleanupGroup struct {
	*tasks.Group
	cleanup func(ctx context.Context)
}

func (g *cleanupGroup) Run(ctx context.Context, scope *tasks.TaskContext) error {
	defer g.cleanup(ctx)
	return g.Group.Run(ctx, scope)
}

func (g *cleanupGroup) WithChildren(children []tasks.Task) tasks.Task {
	return &cleanupGroup{
		Group:   g.Group.WithChildren(children).(*tasks.Group),
		cleanup: g.cleanup,
	}
}

var _ tasks.Parent = (*cleanupGroup)(nil)

// BuildLocalLintersTask builds dev/linters once into a temporary binary for go vet -vettool.
type BuildLocalLintersTask struct {
	Dir    string
	binary *localLintersBinary
}

func (t *BuildLocalLintersTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	scoped.Log(ctx).Info("building local linters", "dir", t.Dir)

	tempDir, err := os.MkdirTemp("", "ap-local-linters-*")
	if err != nil {
		t.binary.err = fmt.Errorf("creating temporary directory for local linters: %w", err)
		return t.binary.err
	}
	t.binary.tempDir = tempDir

	binaryName := "linters"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(tempDir, binaryName)

	if _, err := scope.RunCommand(ctx, tasks.Command{
		Program: "go",
		Args:    []string{"build", "-buildvcs=false", "-o", binaryPath, "."},
		Dir:     t.Dir,
		Env:     []string{"GOWORK=off"},
	}); err != nil {
		t.binary.err = fmt.Errorf("building local linters in %s: %w", t.Dir, err)
		return t.binary.err
	}

	t.binary.path = binaryPath
	return nil
}

func (t *BuildLocalLintersTask) GetName() string {
	return "build-local-linters"
}

func (t *BuildLocalLintersTask) GetChildren() []tasks.Task {
	return nil
}

// LocalLintersTask runs the repository-local vettool binary against a Go module via go vet -vettool -json.
type LocalLintersTask struct {
	Dir    string
	GOOS   []string
	binary *localLintersBinary
}

type vetJSONRelated struct {
	Posn    string `json:"posn"`
	End     string `json:"end"`
	Message string `json:"message"`
}

type vetJSONDiagnostic struct {
	Category string           `json:"category,omitempty"`
	Posn     string           `json:"posn"`
	End      string           `json:"end"`
	Message  string           `json:"message"`
	Related  []vetJSONRelated `json:"related,omitempty"`
}

type vetJSONError struct {
	Err string `json:"error"`
}

type vetDiagnosticKey struct {
	analyzer string
	posn     string
	end      string
	message  string
}

func (t *LocalLintersTask) Run(ctx context.Context, scope *tasks.TaskContext) error {
	log := scoped.Log(ctx)
	log.Info("running local linters", "dir", t.Dir)

	if t.binary.err != nil {
		return fmt.Errorf("local linters binary failed to build: %w", t.binary.err)
	}
	if t.binary.path == "" {
		return fmt.Errorf("local linters binary was not built")
	}

	targetGOOSList := t.GOOS
	if len(targetGOOSList) == 0 {
		targetGOOSList = []string{runtime.GOOS}
	}

	seen := make(map[vetDiagnosticKey]bool)
	seenErrors := make(map[string]bool)
	diagnosticsByAnalyzer := make(map[string][]vetJSONDiagnostic)
	var actionErrors []error

	for _, targetGOOS := range targetGOOSList {
		var env []string
		if targetGOOS != runtime.GOOS {
			env = []string{"GOOS=" + targetGOOS}
		}

		result, err := scope.RunCommand(ctx, tasks.Command{
			Program:               "go",
			Args:                  []string{"vet", "-vettool=" + t.binary.path, "-json", "./..."},
			Dir:                   t.Dir,
			Env:                   env,
			MachineReadableStdout: true,
		})
		if err != nil {
			return fmt.Errorf("local linters failed in %s: %w", t.Dir, err)
		}

		file, err := os.Open(result.StdoutFile)
		if err != nil {
			return fmt.Errorf("opening local linters output in %s: %w", t.Dir, err)
		}
		parseErr := parseVetJSON(file, seen, seenErrors, diagnosticsByAnalyzer, &actionErrors)
		if closeErr := file.Close(); closeErr != nil {
			log.Fine("failed to close local linters output file", "error", closeErr)
		}
		if parseErr != nil {
			return fmt.Errorf("parsing local linters output in %s: %w", t.Dir, parseErr)
		}
	}

	var analyzerNames []string
	for name := range diagnosticsByAnalyzer {
		analyzerNames = append(analyzerNames, name)
	}
	sort.Strings(analyzerNames)

	var errs []error
	for _, name := range analyzerNames {
		diagnostics := diagnosticsByAnalyzer[name]
		sortVetDiagnostics(diagnostics)

		for _, diag := range diagnostics {
			if _, err := fmt.Fprintf(scope.Stderr(), "%s: %s\n", diag.Posn, diag.Message); err != nil {
				log.Fine("failed to write diagnostic", "error", err)
			}
			for _, rel := range diag.Related {
				if _, err := fmt.Fprintf(scope.Stderr(), "%s:\t%s\n", rel.Posn, rel.Message); err != nil {
					log.Fine("failed to write related diagnostic", "error", err)
				}
			}
		}

		errs = append(errs, fmt.Errorf("%s check failed in %s", name, t.Dir))
	}

	errs = append(errs, actionErrors...)
	return errors.Join(errs...)
}

func (t *LocalLintersTask) GetName() string {
	return "local-linters"
}

func (t *LocalLintersTask) GetChildren() []tasks.Task {
	return nil
}

func parseVetJSON(
	reader io.Reader,
	seen map[vetDiagnosticKey]bool,
	seenErrors map[string]bool,
	diagnosticsByAnalyzer map[string][]vetJSONDiagnostic,
	actionErrors *[]error,
) error {
	decoder := json.NewDecoder(reader)
	for {
		var pkgResults map[string]map[string]json.RawMessage
		if err := decoder.Decode(&pkgResults); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("decoding go vet -json stream: %w", err)
		}

		var pkgNames []string
		for pkg := range pkgResults {
			pkgNames = append(pkgNames, pkg)
		}
		sort.Strings(pkgNames)

		for _, pkg := range pkgNames {
			analyzerResults := pkgResults[pkg]
			var analyzerNames []string
			for name := range analyzerResults {
				analyzerNames = append(analyzerNames, name)
			}
			sort.Strings(analyzerNames)

			for _, analyzerName := range analyzerNames {
				trimmed := bytes.TrimSpace(analyzerResults[analyzerName])
				if len(trimmed) == 0 {
					continue
				}
				if trimmed[0] == '{' {
					var analyzerErr vetJSONError
					if err := json.Unmarshal(trimmed, &analyzerErr); err != nil {
						return fmt.Errorf("decoding analyzer error for %s: %w", analyzerName, err)
					}
					if analyzerErr.Err != "" {
						msg := fmt.Sprintf("%s: %s", analyzerName, analyzerErr.Err)
						if !seenErrors[msg] {
							seenErrors[msg] = true
							*actionErrors = append(*actionErrors, errors.New(msg))
						}
					}
					continue
				}

				var diagnostics []vetJSONDiagnostic
				if err := json.Unmarshal(trimmed, &diagnostics); err != nil {
					return fmt.Errorf("decoding diagnostics for %s: %w", analyzerName, err)
				}
				for _, diag := range diagnostics {
					key := vetDiagnosticKey{
						analyzer: analyzerName,
						posn:     diag.Posn,
						end:      diag.End,
						message:  diag.Message,
					}
					if seen[key] {
						continue
					}
					seen[key] = true
					diagnosticsByAnalyzer[analyzerName] = append(diagnosticsByAnalyzer[analyzerName], diag)
				}
			}
		}
	}
}

func sortVetDiagnostics(diagnostics []vetJSONDiagnostic) {
	sort.Slice(diagnostics, func(i, j int) bool {
		fileI, lineI, colI := parseVetPosition(diagnostics[i].Posn)
		fileJ, lineJ, colJ := parseVetPosition(diagnostics[j].Posn)
		if fileI != fileJ {
			return fileI < fileJ
		}
		if lineI != lineJ {
			return lineI < lineJ
		}
		if colI != colJ {
			return colI < colJ
		}
		if diagnostics[i].Category != diagnostics[j].Category {
			return diagnostics[i].Category < diagnostics[j].Category
		}
		return diagnostics[i].Message < diagnostics[j].Message
	})
}

func parseVetPosition(posn string) (filename string, line, column int) {
	lastColon := strings.LastIndexByte(posn, ':')
	if lastColon == -1 {
		return posn, 0, 0
	}
	n1, err := strconv.Atoi(posn[lastColon+1:])
	if err != nil {
		return posn, 0, 0
	}
	rest := posn[:lastColon]
	prevColon := strings.LastIndexByte(rest, ':')
	if prevColon == -1 {
		return rest, n1, 0
	}
	n2, err := strconv.Atoi(rest[prevColon+1:])
	if err != nil {
		return rest, n1, 0
	}
	return rest[:prevColon], n2, n1
}
