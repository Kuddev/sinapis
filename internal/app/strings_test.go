package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// Check source call sites so a newly added UI label fails with its exact file
// and line when its English translation is missing. Dynamic guest values are
// intentionally outside this check.
func TestStaticUITranslationsCovered(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") || path == "strings.go" {
			continue
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		checkLiteral := func(expr ast.Expr) {
			literal, ok := expr.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return
			}
			value, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			if hasChinese(value) && english[value] == "" {
				t.Errorf("%s: missing English translation for %q", files.Position(literal.Pos()), value)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			// These declarations feed translated labels through local variables,
			// so direct tr call sites alone cannot discover their messages.
			switch decl := node.(type) {
			case *ast.ValueSpec:
				for _, name := range decl.Names {
					switch name.Name {
					case "navigation", "wizardSteps", "detailTabs", "appearanceOptions":
						for _, value := range decl.Values {
							ast.Inspect(value, func(n ast.Node) bool {
								if expr, ok := n.(ast.Expr); ok {
									checkLiteral(expr)
								}
								return true
							})
						}
					}
				}
			case *ast.FuncDecl:
				switch decl.Name.Name {
				case "actionLabel", "stateLabel", "stepLabel", "runtimeLabel", "engineLabel":
					ast.Inspect(decl.Body, func(n ast.Node) bool {
						if result, ok := n.(*ast.ReturnStmt); ok {
							for _, value := range result.Results {
								checkLiteral(value)
							}
						}
						return true
					})
				}
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			var indices []int
			switch method.Sel.Name {
			case "tr":
				indices = []int{0}
			case "title":
				indices = []int{1, 2}
			case "property":
				indices = []int{1}
			default:
				return true
			}
			for _, index := range indices {
				if index >= len(call.Args) {
					continue
				}
				checkLiteral(call.Args[index])
			}
			return true
		})
	}
}

func TestTranslationKeepsDynamicValuesAndFormatting(t *testing.T) {
	m := &Model{}
	m.settings.Language = "en"
	if got := m.tr("资料库"); got != "Library" {
		t.Fatalf("library: %q", got)
	}
	for _, value := range []string{"资料库 · My iPhone 17", "/Applications/我的应用.app", "Guest error: 文件不存在", ""} {
		if got := m.tr(value); got != value {
			t.Errorf("dynamic value changed: %q -> %q", value, got)
		}
	}
	m.settings.Language = "zh-CN"
	for source := range english {
		if got := m.tr(source); got != source {
			t.Errorf("Chinese text changed: %q -> %q", source, got)
		}
	}
	// Preserve argument types, indexes and precision in formatted messages.
	directives := regexp.MustCompile(`%(?:\[[0-9]+\])?[-+# 0]*(?:[0-9]+|\*)?(?:\.(?:[0-9]+|\*))?(?:\[[0-9]+\])?[vTtbcdoOqxXUeEfFgGsp%]`)
	for source, translated := range english {
		if strings.TrimSpace(translated) == "" || hasChinese(translated) {
			t.Errorf("invalid English translation %q: %q", source, translated)
		}
		if expected := directives.FindAllString(source, -1); len(expected) > 0 && !reflect.DeepEqual(expected, directives.FindAllString(translated, -1)) {
			t.Errorf("format arguments changed for %q: %q", source, translated)
		}
	}
}

func TestTranslationLookupDoesNotAllocate(t *testing.T) {
	m := &Model{}
	m.settings.Language = "en"
	if got := testing.AllocsPerRun(1000, func() { _ = m.tr("资料库") }); got != 0 {
		t.Fatalf("translation allocated %.0f times per lookup", got)
	}
}

func hasChinese(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
}
