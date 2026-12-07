package provider

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestArchitectureGuardNoHardcodedPinsOrWeakSandboxes(t *testing.T) {
	exactVersion := regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$`)
	sha256Text := regexp.MustCompile(`^[a-f0-9]{64}$`)
	specificPins := map[string]string{
		"gpt-6-luna":              "model-pin",
		"openai-codex":            "provider-pin",
		"openai-codex-responses":  "model-api-pin",
		"Logged in using ChatGPT": "login-label-pin",
		"/Library/Developer/CommandLineTools/usr/bin/git": "toolchain-path-pin",
	}

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var findings []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".local", ".agents", ".codex", "node_modules", "dist", "vendor", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			return parseErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		relSlash := filepath.ToSlash(rel)
		report := func(kind string, pos token.Pos, detail string) {
			findings = append(findings, kind+"\t"+relSlash+":"+strconv.Itoa(fset.Position(pos).Line)+"\t"+detail)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.BasicLit:
				if typed.Kind != token.STRING {
					return true
				}
				value, unquoteErr := strconv.Unquote(typed.Value)
				if unquoteErr != nil {
					return true
				}
				switch {
				case specificPins[value] != "":
					report(specificPins[value], typed.Pos(), value)
				case exactVersion.MatchString(value) && !(relSlash == "internal/httpapi/mcp.go" && value == "1.0.0"):
					report("version-literal", typed.Pos(), value)
				case sha256Text.MatchString(value):
					report("sha256-literal", typed.Pos(), "64 hex characters")
				case strings.Contains(value, "(allow default)"):
					report("seatbelt-allow-default", typed.Pos(), value)
				case value == "--no-builtin-tools":
					report("pi-tool-mode-literal", typed.Pos(), value)
				}
			case *ast.FuncDecl:
				if typed.Body != nil && (typed.Name.Name == "isolatedCommand" || typed.Name.Name == "piIsolatedCommand" || typed.Name.Name == "piProbeIsolatedCommand") {
					ast.Inspect(typed.Body, func(inner ast.Node) bool {
						ret, ok := inner.(*ast.ReturnStmt)
						if !ok || len(ret.Results) != 1 {
							return true
						}
						call, ok := ret.Results[0].(*ast.CallExpr)
						if !ok || len(call.Args) == 0 {
							return true
						}
						fn, ok := call.Fun.(*ast.SelectorExpr)
						if !ok || (fn.Sel.Name != "Command" && fn.Sel.Name != "CommandContext") {
							return true
						}
						idx := 0
						if fn.Sel.Name == "CommandContext" {
							idx = 1
						}
						if len(call.Args) <= idx {
							return true
						}
						pkg, okPkg := fn.X.(*ast.Ident)
						target, okPath := call.Args[idx].(*ast.Ident)
						if okPkg && pkg.Name == "exec" && okPath && target.Name == "path" {
							report("direct-command-in-isolation", ret.Pos(), typed.Name.Name)
						}
						return true
					})
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("architecture guard findings:\n%s", strings.Join(findings, "\n"))
	}
}

func TestArchitectureGuardEnvFreeBuild(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "..", "go.mod")); err != nil {
		t.Fatal(err)
	}
}
