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

package gotool

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/fileutils"
)

// Env returns an environment derived from base with GOROOT set to goBinary's
// install directory, GOTOOLCHAIN=local, and goBinary's directory prepended to PATH.
func Env(base []string, goBinary string) []string {
	installDir := filepath.Dir(filepath.Dir(goBinary))
	filtered := make([]string, 0, len(base)+2)
	for _, entry := range base {
		if strings.HasPrefix(entry, "GOROOT=") || strings.HasPrefix(entry, "GOTOOLCHAIN=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	filtered = append(filtered, "GOROOT="+installDir, "GOTOOLCHAIN=local")
	return fileutils.PrependPath(filtered, filepath.Dir(goBinary))
}

// RunGo executes the pinned Go binary with GOROOT set to the install directory and GOTOOLCHAIN=local.
func RunGo(ctx context.Context, version string, args []string, stdout, stderr io.Writer, stdin io.Reader) error {
	goBinary, err := EnsureGo(ctx, version)
	if err != nil {
		return fmt.Errorf("failed to prepare go: %w", err)
	}

	command := exec.CommandContext(ctx, goBinary, args...)
	command.Stdout = stdout
	command.Stderr = stderr
	command.Stdin = stdin
	command.Env = Env(os.Environ(), goBinary)

	return command.Run()
}
