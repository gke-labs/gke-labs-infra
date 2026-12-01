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

package cmd

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/baseline"
	"github.com/gke-labs/gke-labs-infra/ap/pkg/sourcetree"
	"k8s.io/klog/v2"
)

func TestRunLint_UnknownKeyFails(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	apDir := filepath.Join(tmpDir, ".ap")
	if err := os.Mkdir(apDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/test\n\ngo 1.27\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Misspelled key under lint.analyzers.unused
	yamlContent := `
lint:
  analyzers:
    unused:
      skipGenerted: false
`
	if err := os.WriteFile(filepath.Join(apDir, "go.yaml"), []byte(yamlContent), 0644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(tmpDir)

	opt := LintOptions{
		RootOptions: &RootOptions{
			RepoRoot: tmpDir,
			Dir:      tmpDir,
			DryRun:   true,
		},
	}
	err := RunLint(t.Context(), opt)
	if err == nil {
		t.Fatalf("expected RunLint to fail with unknown key error")
	}
	if !strings.Contains(err.Error(), `"lint.analyzers.unused.skipGenerted"`) {
		t.Errorf("expected error to name key path \"lint.analyzers.unused.skipGenerted\", got: %v", err)
	}
	if !strings.Contains(err.Error(), `"skipGenerated"`) {
		t.Errorf("expected error to suggest \"skipGenerated\", got: %v", err)
	}
}

func TestRunLint_ClosewriterBaseline(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmpDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	apDir := filepath.Join(tmpDir, ".ap")
	if err := os.Mkdir(apDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/test\n\ngo 1.27\n"), 0644); err != nil {
		t.Fatal(err)
	}

	codeWithFinding := `package main

import (
	"log"
	"os"
)

func writeData(dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		if err := f.Close(); err != nil {
			log.Printf("failed: %v", err)
		}
	}()
	return nil
}

func main() {
	if err := writeData("test.txt"); err != nil {
		log.Fatal(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(codeWithFinding), 0644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(tmpDir)

	opt := LintOptions{
		RootOptions: &RootOptions{
			RepoRoot: tmpDir,
			Dir:      tmpDir,
		},
	}

	// 1. ap lint fails with closewriter error
	err := RunLint(t.Context(), opt)
	if err == nil {
		t.Fatalf("expected RunLint to fail on closewriter finding")
	}
	if !strings.Contains(err.Error(), "closewriter check failed") {
		t.Fatalf("expected closewriter check failure, got: %v", err)
	}

	// 2. ap lint --write-baseline creates .ap/closewriter-baseline.txt with one line
	optWrite := LintOptions{
		RootOptions: &RootOptions{
			RepoRoot: tmpDir,
			Dir:      tmpDir,
		},
		WriteBaseline: true,
	}
	if err := RunLint(t.Context(), optWrite); err != nil {
		t.Fatalf("ap lint --write-baseline failed: %v", err)
	}

	baselineFile := filepath.Join(apDir, "closewriter-baseline.txt")
	entries, err := baseline.Load(baselineFile)
	if err != nil {
		t.Fatalf("failed to load baseline: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 baseline entry, got %d", len(entries))
	}
	if entries[0].File != "main.go" || entries[0].EnclosingFunc != "writeData" {
		t.Errorf("unexpected baseline entry: %+v", entries[0])
	}

	// 3. ap lint passes
	if err := RunLint(t.Context(), opt); err != nil {
		t.Fatalf("expected ap lint to pass with baseline, got: %v", err)
	}

	// 4. fixing the code reports the stale entry
	fixedCode := `package main

import (
	"log"
	"os"
)

func writeData(dst string) (retErr error) {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		if err := f.Close(); err != nil && retErr == nil {
			retErr = err
		}
	}()
	return nil
}

func main() {
	if err := writeData("test.txt"); err != nil {
		log.Fatal(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte(fixedCode), 0644); err != nil {
		t.Fatal(err)
	}

	// Capture stdout with verbosity -v=1 to verify stale baseline entry report for passing task
	fs := flag.NewFlagSet("klog", flag.ContinueOnError)
	klog.InitFlags(fs)
	_ = fs.Set("v", "1")
	defer fs.Set("v", "0")

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	lintErr := RunLint(t.Context(), opt)

	w.Close()
	os.Stdout = oldStdout

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	output := buf.String()

	if lintErr != nil {
		t.Fatalf("expected ap lint to pass after fix, got: %v", lintErr)
	}
	if !strings.Contains(output, "stale baseline entry") {
		t.Errorf("expected output to report stale baseline entry, got:\n%s", output)
	}
}

func TestRunLint_SubtreeOverride(t *testing.T) {
	repoRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(repoRoot, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	rootApDir := filepath.Join(repoRoot, ".ap")
	if err := os.Mkdir(rootApDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootApDir, "go.yaml"), []byte("govulncheck:\n  enabled: true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "go.mod"), []byte("module example.com/root\n\ngo 1.27\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	subDir := filepath.Join(repoRoot, "sub")
	if err := os.MkdirAll(filepath.Join(subDir, ".ap"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, ".ap", "ap.yaml"), []byte("version: latest\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, ".ap", "go.yaml"), []byte("govulncheck:\n  enabled: false\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "go.mod"), []byte("module example.com/root/sub\n\ngo 1.27\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "sub.go"), []byte("package sub\n\nfunc Sub() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(repoRoot)

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	opt := LintOptions{
		RootOptions: &RootOptions{
			RepoRoot: repoRoot,
			Dir:      repoRoot,
			DryRun:   true,
		},
	}
	err = RunLint(t.Context(), opt)

	w.Close()
	os.Stdout = oldStdout

	var buf bytes.Buffer
	if _, copyErr := io.Copy(&buf, r); copyErr != nil {
		t.Fatal(copyErr)
	}
	output := buf.String()

	if err != nil {
		t.Fatalf("expected ap lint --dry-run to succeed, got: %v", err)
	}

	subIdx := strings.Index(output, "go-lint-sub")
	if subIdx == -1 {
		t.Fatalf("expected output to contain go-lint-sub, got:\n%s", output)
	}
	rootSection := output[:subIdx]
	subSection := output[subIdx:]
	if nextSectionIdx := strings.Index(subSection, "\n  portability"); nextSectionIdx != -1 {
		subSection = subSection[:nextSectionIdx]
	}
	if !strings.Contains(rootSection, "govulncheck") {
		t.Errorf("expected root module to have govulncheck, got:\n%s", rootSection)
	}
	if strings.Contains(subSection, "govulncheck") {
		t.Errorf("expected sub module not to have govulncheck, got:\n%s", subSection)
	}
}

func TestRunLint_LocalLinters(t *testing.T) {
	// Resolve the local module cache path of golang.org/x/tools before chdir so the
	// fixture builds offline without hardcoding a module version.
	toolsModOut, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Version}}\t{{.Dir}}", "golang.org/x/tools").Output()
	if err != nil {
		t.Fatalf("locating golang.org/x/tools module: %v", err)
	}
	parts := strings.Split(strings.TrimSpace(string(toolsModOut)), "\t")
	if len(parts) != 2 {
		t.Fatalf("unexpected go list output: %q", string(toolsModOut))
	}
	toolsVersion, toolsDir := parts[0], parts[1]

	otherGOOS := "darwin"
	if runtime.GOOS == "darwin" {
		otherGOOS = "linux"
	}
	otherFile := fmt.Sprintf("other_%s.go", otherGOOS)

	repoRoot := t.TempDir()
	files := map[string]string{
		".git/config": "",
		"go.mod":      "module example.com/fixture\n\ngo 1.27\n",
		"main.go": `package main

func main() {
	forbiddenIdent()
}

func forbiddenIdent() {}
`,
		otherFile: "package main\n\nvar _ = forbiddenIdent\n",
		"dev/linters/go.mod": fmt.Sprintf(
			"module example.com/fixture/dev/linters\n\ngo 1.27\n\nrequire golang.org/x/tools %s\n\nreplace golang.org/x/tools => %s\n",
			toolsVersion, toolsDir,
		),
		"dev/linters/main.go": `package main

import (
	"example.com/fixture/dev/linters/forbid"
	"golang.org/x/tools/go/analysis/unitchecker"
)

func main() {
	unitchecker.Main(forbid.Analyzer)
}
`,
		// Includes an identifier named forbiddenIdent so the test also proves
		// dev/linters is not passed to its own vettool.
		"dev/linters/forbid/forbid.go": `package forbid

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"
)

const forbiddenIdent = "forbiddenIdent"

var Analyzer = &analysis.Analyzer{
	Name: "forbid",
	Doc:  "reports references to forbiddenIdent",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			if ident, ok := n.(*ast.Ident); ok && ident.Name == forbiddenIdent {
				pass.Reportf(ident.Pos(), "forbidden identifier %s", ident.Name)
			}
			return true
		})
	}
	return nil, nil
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(repoRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	tidyCmd := exec.CommandContext(t.Context(), "go", "mod", "tidy")
	tidyCmd.Dir = filepath.Join(repoRoot, "dev", "linters")
	tidyCmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy in fixture dev/linters: %v\n%s", err, out)
	}

	t.Chdir(repoRoot)

	runLintCaptured := func(dryRun bool) (string, error) {
		sourcetree.ResetCache()
		var lintErr error
		output := captureStdout(t, func() {
			lintErr = RunLint(t.Context(), LintOptions{
				RootOptions: &RootOptions{
					RepoRoot: repoRoot,
					Dir:      repoRoot,
					DryRun:   dryRun,
				},
			})
		})
		return output, lintErr
	}

	// 1. With the forbidden construct present, ap lint fails with the analyzer diagnostic.
	output, err := runLintCaptured(false)
	if err == nil {
		t.Fatalf("expected ap lint to fail on local analyzer finding; output:\n%s", output)
	}
	if !strings.Contains(err.Error(), "forbid check failed") {
		t.Errorf("expected error to mention 'forbid check failed', got: %v", err)
	}
	if !strings.Contains(output, "main.go:4:2: forbidden identifier forbiddenIdent") {
		t.Errorf("expected output to contain diagnostic location and message, got:\n%s", output)
	}
	if strings.Count(output, "main.go:4:2: forbidden identifier forbiddenIdent") != 1 {
		t.Errorf("expected main.go diagnostic to be deduplicated across GOOS runs, got:\n%s", output)
	}
	if !strings.Contains(output, otherFile+":3:9: forbidden identifier forbiddenIdent") {
		t.Errorf("expected output to contain non-host GOOS diagnostic in %s, got:\n%s", otherFile, output)
	}

	// 2. With the construct removed, ap lint passes (and dev/linters itself is linted cleanly without self-vetting).
	cleanMain := "package main\n\nfunc main() {}\n"
	if err := os.WriteFile(filepath.Join(repoRoot, "main.go"), []byte(cleanMain), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repoRoot, otherFile)); err != nil {
		t.Fatal(err)
	}
	output, err = runLintCaptured(false)
	if err != nil {
		t.Fatalf("expected ap lint to pass after removing construct, got: %v\noutput:\n%s", err, output)
	}

	// 3. Without dev/linters/, behaviour is unchanged even when the construct is present.
	if err := os.RemoveAll(filepath.Join(repoRoot, "dev")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, "main.go"), []byte(files["main.go"]), 0644); err != nil {
		t.Fatal(err)
	}
	dryRunOut, err := runLintCaptured(true)
	if err != nil {
		t.Fatalf("expected ap lint --dry-run to succeed without dev/linters, got: %v", err)
	}
	if strings.Contains(dryRunOut, "local-linters") {
		t.Errorf("did not expect local-linters tasks without dev/linters, got:\n%s", dryRunOut)
	}
	output, err = runLintCaptured(false)
	if err != nil {
		t.Fatalf("expected ap lint to pass without dev/linters, got: %v\noutput:\n%s", err, output)
	}
}
