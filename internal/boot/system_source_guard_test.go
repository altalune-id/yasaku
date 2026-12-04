package boot

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const sessionPkg = "altalune.id/yasaku/internal/platform/session"

// SECURITY: the system principal must never be built or recognized outside the stdio entry and the platform seams that resolve it.
func TestSourceSystem_OnlyInAllowedFiles(t *testing.T) {
	root := filepath.Join("..", "..")
	allowedDirs := []string{
		filepath.Join(root, "internal", "platform", "session"),
		filepath.Join(root, "internal", "platform", "authz"),
		filepath.Join(root, "internal", "platform", "audit"),
	}
	allowedFile := filepath.Join(root, "internal", "boot", "mcp_stdio.go")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		if path == allowedFile || inAnyDir(path, allowedDirs) {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		pkg := importName(f, sessionPkg)
		if callsPkgFunc(f, pkg, "System", "SourceSystem") || convertsToSource(f, pkg) {
			t.Errorf("%s refers to session.System or session.SourceSystem, or converts to session.Source; only the stdio entry and the platform seams may", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func convertsToSource(f *ast.File, pkg string) bool {
	if pkg == "" {
		return false
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return !found
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return !found
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == pkg && sel.Sel.Name == "Source" {
			found = true
		}
		return !found
	})
	return found
}

func inAnyDir(path string, dirs []string) bool {
	for _, dir := range dirs {
		if filepath.Dir(path) == dir {
			return true
		}
	}
	return false
}
