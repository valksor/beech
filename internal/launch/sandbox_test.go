package launch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A new start of a process must go through inside(), or be listed here with what it starts.
func TestEveryStartIsKnown(t *testing.T) {
	want := map[string]bool{
		// The programs of packages: each goes into the sandbox.
		"internal/launch/launch.go Exec": true, "internal/launch/tool.go wait": true,
		"internal/launch/server.go Start": true, "internal/launch/parent.go supervise": true,
		// The sandbox itself, tried with a program of the system.
		"internal/sandbox/sandbox.go Check": false, "internal/sandbox/bwrap.go tryBwrap": false,
		// What runs inside the sandbox of Linux, and starts the program there.
		"internal/sandbox/relay.go relay": false,
		// The bundled scanner has its own sandbox with read-only access to the staged snapshot.
		"internal/sandbox/scanner.go Scanner": false,
		// The system codesign tool checks the bundled scanner before it can start.
		"internal/ripscan/signed.go runSignatureCheck": false,
		// The worker of "execute" is Beech itself, which sandbox.Alone confines with nothing of a package.
		"internal/launch/worker.go StartWorker": false,
		// Programs that Beech starts for itself: runtimes, git, the keychain, the browser, its worker, test and build tools.
		"internal/launch/runtimes.go Version": false, "internal/store/git.go gitCommand": false,
		"internal/secrets/keychain.go security": false, "internal/ui/link.go (outside a function)": false,
		"internal/hooks/queue.go startWorker": false, "cmd/beech-record/main.go wrap": false,
		"internal/lsp/lsptest/lsptest.go handle": false,
		"internal/testrepo/testrepo.go Git":      false, "internal/tools/notices/main.go goTool": false,
		"internal/tools/changelog/main.go git": false,
	}
	starts := map[string]string{"exec": "Command CommandContext Cmd", "syscall": "Exec ForkExec StartProcess",
		"os": "StartProcess"}
	got := map[string]bool{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		for _, declared := range file.Decls {
			var starting, confined bool
			ast.Inspect(declared, func(node ast.Node) bool {
				var used ast.Expr
				switch node := node.(type) {
				case *ast.CallExpr:
					used = node.Fun
				case *ast.CompositeLit:
					used = node.Type
				}
				if selector, ok := used.(*ast.SelectorExpr); ok {
					if from, ok := selector.X.(*ast.Ident); ok {
						starting = starting || slices.Contains(strings.Fields(starts[from.Name]), selector.Sel.Name)
					}
					confined = confined || selector.Sel.Name == "inside"
				}
				return true
			})
			if starting {
				// A start outside a function has no name, and no listed one is like that.
				function, _ := declared.(*ast.FuncDecl)
				in := "(outside a function)"
				if function != nil {
					in = function.Name.Name
				}
				got[filepath.ToSlash(name)+" "+in] = confined
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("the starts of processes are %v, want %v", got, want)
	}
}
