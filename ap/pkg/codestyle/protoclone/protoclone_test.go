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

package protoclone

import (
	"path/filepath"
	"testing"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/fileset"
	"golang.org/x/tools/go/analysis/analysistest"
)

func TestProtoClone(t *testing.T) {
	testdata := analysistest.TestData()
	analysistest.Run(t, testdata, NewAnalyzer(fileset.Policy{}), "a", "aliased")
}

func TestProtoClone_GeneratedSkip(t *testing.T) {
	testdata := analysistest.TestData()
	policy, err := fileset.NewPolicy(true, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata, NewAnalyzer(policy), "generated_skip")
}

func TestProtoClone_GeneratedCheck(t *testing.T) {
	testdata := analysistest.TestData()
	policy, err := fileset.NewPolicy(false, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata, NewAnalyzer(policy), "generated_check")
}

func TestProtoClone_SkipTests(t *testing.T) {
	testdata := analysistest.TestData()
	policy, err := fileset.NewPolicy(false, true, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata, NewAnalyzer(policy), "skip_tests")
}

func TestProtoClone_WithoutCloneOf(t *testing.T) {
	testdata := filepath.Join(analysistest.TestData(), "without_cloneof")
	analysistest.Run(t, testdata, NewAnalyzer(fileset.Policy{}), "a")
}
