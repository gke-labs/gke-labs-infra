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
	"go/ast"
	"go/types"

	"github.com/gke-labs/gke-labs-infra/ap/pkg/codestyle/fileset"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

const (
	protoPackagePath          = "google.golang.org/protobuf/proto"
	messageUseCloneOf         = "use proto.CloneOf instead of proto.Clone"
	messageUseCloneOfNoAssert = "use proto.CloneOf instead of proto.Clone; the wrapping type assertion is no longer needed"
)

// NewAnalyzer creates a protoclone analyzer configured with policy.
func NewAnalyzer(policy fileset.Policy) *analysis.Analyzer {
	return &analysis.Analyzer{
		Name:     "protoclone",
		Doc:      "check for google.golang.org/protobuf/proto.Clone calls that can use proto.CloneOf",
		Requires: []*analysis.Analyzer{inspect.Analyzer},
		Run: func(pass *analysis.Pass) (any, error) {
			return run(pass, policy)
		},
	}
}

func run(pass *analysis.Pass, policy fileset.Policy) (any, error) {
	astInspector := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)

	skippedFiles := make(map[*ast.File]bool, len(pass.Files))
	for _, file := range pass.Files {
		if policy.ShouldSkipAST(pass.Fset, file) {
			skippedFiles[file] = true
		}
	}

	nodeFilter := []ast.Node{
		(*ast.CallExpr)(nil),
	}

	astInspector.WithStack(nodeFilter, func(node ast.Node, push bool, stack []ast.Node) bool {
		if !push {
			return true
		}

		if len(stack) > 0 {
			if file, ok := stack[0].(*ast.File); ok && skippedFiles[file] {
				return true
			}
		}

		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}

		function := calledFunction(pass, call)
		if function == nil || function.Name() != "Clone" {
			return true
		}

		importedPackage := function.Pkg()
		if importedPackage == nil || importedPackage.Path() != protoPackagePath {
			return true
		}

		if !hasCloneOf(importedPackage) {
			return true
		}

		message := messageUseCloneOf
		if hasRedundantTypeAssertion(pass, call, stack) {
			message = messageUseCloneOfNoAssert
		}

		pass.Report(analysis.Diagnostic{
			Pos:      call.Pos(),
			Message:  message,
			Category: "protoclone",
		})

		return true
	})

	return nil, nil
}

func calledFunction(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	var identifier *ast.Ident
	switch callee := ast.Unparen(call.Fun).(type) {
	case *ast.SelectorExpr:
		identifier = callee.Sel
	case *ast.Ident:
		identifier = callee
	default:
		return nil
	}

	function, ok := pass.TypesInfo.Uses[identifier].(*types.Func)
	if !ok {
		return nil
	}

	signature, ok := function.Type().(*types.Signature)
	if !ok || signature.Recv() != nil {
		return nil
	}
	return function
}

func hasCloneOf(importedPackage *types.Package) bool {
	scope := importedPackage.Scope()
	if scope == nil {
		return false
	}
	_, ok := scope.Lookup("CloneOf").(*types.Func)
	return ok
}

func hasRedundantTypeAssertion(pass *analysis.Pass, call *ast.CallExpr, stack []ast.Node) bool {
	if len(call.Args) != 1 {
		return false
	}

	child := ast.Node(call)
	for i := len(stack) - 2; i >= 0; i-- {
		switch parent := stack[i].(type) {
		case *ast.ParenExpr:
			child = parent
		case *ast.TypeAssertExpr:
			if parent.X != child || parent.Type == nil {
				return false
			}
			argumentType := pass.TypesInfo.TypeOf(call.Args[0])
			assertedType := pass.TypesInfo.TypeOf(parent.Type)
			if argumentType == nil || assertedType == nil || argumentType == types.Typ[types.UntypedNil] {
				return false
			}
			return types.AssignableTo(argumentType, assertedType)
		default:
			return false
		}
	}
	return false
}
