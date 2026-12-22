package provider

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestArchitectureGuardNoHardcodedPinsOrWeakSandboxes(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if findings := architectureGuardFindings(t, root); len(findings) != 0 {
		t.Fatalf("架构检查发现违规项\n%s", strings.Join(findings, "\n"))
	}
}

func architectureGuardFindings(t *testing.T, root string) []string {
	t.Helper()
	upperLayer := regexp.MustCompile(`^(internal/(domain|platform|store|httpapi)|cmd/workspace)/`)
	providerID := regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(codex|pi|claude|opencode)(?:$|[^a-z0-9])`)
	exactVersion := regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$`)
	sha256Text := regexp.MustCompile(`^[a-f0-9]{64}$`)
	specificPins := map[string]string{
		"gpt-6-luna":              "model-pin",
		"openai-codex":            "provider-pin",
		"openai-codex-responses":  "model-api-pin",
		"Logged in using ChatGPT": "login-label-pin",
		"/Library/Developer/CommandLineTools/usr/bin/git": "toolchain-path-pin",
	}

	fset := token.NewFileSet()
	var findings []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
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
		checkProvider := upperLayer.MatchString(relSlash)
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
				if checkProvider {
					if match := providerID.FindStringSubmatch(value); match != nil {
						report("硬编码厂商 ID", typed.Pos(), match[1])
					}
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
			case *ast.TypeAssertExpr:
				_, anonymous := ast.Unparen(typed.Type).(*ast.InterfaceType)
				sel, ok := ast.Unparen(typed.X).(*ast.SelectorExpr)
				if checkProvider && anonymous && ok && sel.Sel.Name == "provider" {
					report("匿名接口断言", typed.Pos(), sel.Sel.Name)
				}
			case *ast.FuncDecl:
				if typed.Body != nil && typed.Name.Name == "piProbeIsolatedCommand" {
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
	return findings
}

func TestArchitectureGuardProviderBoundaries(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"cmd/workspace/flags/driver.go":       `const id = "OpEnCoDe"`,
		"internal/domain/id.go":               "const id = `pI`",
		"internal/domain/model.go":            "type model struct { ID string `json:\"pi_model\"` }",
		"internal/httpapi/routes.go":          `const path = "/api/v1/providers/pi/connection"`,
		"internal/platform/accounts.go":       `const id = "Co\x64eX"`,
		"internal/platform/driver/probe.go":   `var _ = s.provider.(interface{ Probe() })`,
		"internal/platform/status.go":         `var _ = (s.provider).((interface{ Status() }))`,
		"internal/store/accounts.go":          "const query = `SELECT 'claude'`",
		"internal/store/nested/key.go":        `const id = "CLAUDE"`,
		"internal/domain/words.go":            `const label = "api pin compile codexes claudes opencoder pi2"`,
		"internal/platform/named.go":          `var _ = s.provider.(domain.DriverCatalog)`,
		"internal/platform/other.go":          `var _ = s.other.(interface{ Probe() })`,
		"internal/httpapi/testdata/client.go": `const id = "codex"`,
		"internal/platform/service_test.go":   `var _ = s.provider.(interface{ Probe() })`,
		"internal/proc/tool.go":               `const id = "pi"`,
		"internal/provider/driver.go":         `const id, version = "claude", "1.2.3"`,
		"internal/provider/probe.go":          `var _ = s.provider.(interface{ Probe() })`,
		"cmd/workspaces/flags.go":             `const id = "opencode"`,
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package fixture\n"+body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"硬编码厂商 ID\tcmd/workspace/flags/driver.go:2\tOpEnCoDe",
		"硬编码厂商 ID\tinternal/domain/id.go:2\tpI",
		"硬编码厂商 ID\tinternal/domain/model.go:2\tpi",
		"硬编码厂商 ID\tinternal/httpapi/routes.go:2\tpi",
		"硬编码厂商 ID\tinternal/platform/accounts.go:2\tCodeX",
		"匿名接口断言\tinternal/platform/driver/probe.go:2\tprovider",
		"匿名接口断言\tinternal/platform/status.go:2\tprovider",
		"version-literal\tinternal/provider/driver.go:2\t1.2.3",
		"硬编码厂商 ID\tinternal/store/accounts.go:2\tclaude",
		"硬编码厂商 ID\tinternal/store/nested/key.go:2\tCLAUDE",
	}
	if got := architectureGuardFindings(t, root); !slices.Equal(got, want) {
		t.Fatalf("架构检查结果不符\n实际结果\n%s\n预期结果\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestArchitectureGuardEnvFreeBuild(t *testing.T) {
	if _, err := os.Stat(filepath.Join("..", "..", "go.mod")); err != nil {
		t.Fatal(err)
	}
}
