package design

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var visualMethods = map[string]bool{"Rounded": true, "RoundedOutline": true, "RoundedBorder": true, "WithAlpha": true, "Size": true, "Width": true, "Height": true, "MinWidth": true, "MinHeight": true, "MaxWidth": true, "MaxHeight": true, "Pad": true, "PadX": true, "PadY": true, "PadSides": true, "PadTop": true, "PadBottom": true, "PadLeft": true, "PadRight": true, "Gap": true, "LineGap": true, "MarginTop": true, "MarginBottom": true, "MarginLeft": true, "MarginRight": true, "FontSize": true, "LineHeight": true, "Radius": true, "Border": true, "Stroke": true, "Ring": true, "Opacity": true, "Top": true, "Bottom": true, "Left": true, "Right": true, "Inset": true, "At": true}
var visualTypes = map[string]bool{"Rect": true, "Size": true, "Point": true, "Color": true, "TextStyle": true, "ShadowStyle": true, "VisualTransform": true, "IconTransform": true, "ModalSpec": true, "DrawerSpec": true, "PathStyle": true, "Motion": true, "SpringToken": true}

func visualLiteral(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && (lit.Kind == token.INT || lit.Kind == token.FLOAT) {
			found = true
		}
		return true
	})
	return found
}
func violations(filename string, source any) []string {
	files := token.NewFileSet()
	tree, err := parser.ParseFile(files, filename, source, 0)
	if err != nil {
		return []string{err.Error()}
	}
	var errors []string
	ast.Inspect(tree, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "RGB" || sel.Sel.Name == "RGBA" || sel.Sel.Name == "RGB24" {
				errors = append(errors, files.Position(x.Pos()).String()+": page color constructor")
			}
			if visualMethods[sel.Sel.Name] {
				for _, arg := range x.Args {
					if visualLiteral(arg) {
						errors = append(errors, files.Position(arg.Pos()).String()+": visual literal in "+sel.Sel.Name)
					}
				}
			}
		case *ast.CompositeLit:
			sel, ok := x.Type.(*ast.SelectorExpr)
			if !ok || !visualTypes[sel.Sel.Name] {
				return true
			}
			for _, field := range x.Elts {
				kv, ok := field.(*ast.KeyValueExpr)
				if ok && visualLiteral(kv.Value) {
					errors = append(errors, files.Position(kv.Pos()).String()+": visual literal in "+sel.Sel.Name)
				}
			}
		}
		return true
	})
	return errors
}
func TestPageVisualValuesComeFromTokens(t *testing.T) {
	entries, err := os.ReadDir("../app")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		for _, v := range violations(filepath.Join("../app", e.Name()), nil) {
			t.Error(v)
		}
	}
}
func TestVisualLintRejectsNestedLiteralAndColor(t *testing.T) {
	bad := `package page;func view(){box.Width(400);box.Pad(8+4);canvas(gfx.Rect{Width:300});color:=gfx.RGB24(0xffffff);_=color}`
	if got := violations("bad.go", bad); len(got) != 4 {
		t.Fatalf("expected four literal violations, got %v", got)
	}
	good := `package page;func view(){box.Width(design.CardBasis);canvas(gfx.Rect{Width:r.Width*design.Half});box.Pad(design.S8)}`
	if got := violations("good.go", good); len(got) != 0 {
		t.Fatal(got)
	}
}
