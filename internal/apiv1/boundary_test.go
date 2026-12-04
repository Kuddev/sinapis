package apiv1

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestClientsCannotImportEngineStorageOrService(t *testing.T) {
	for _, dir := range []string{"../app", "../cli", "../../cmd/sinapis"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, entry.Name()), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range file.Imports {
				path, _ := strconv.Unquote(spec.Path.Value)
				for _, layer := range []string{"engine", "store", "service", "runtimeui"} {
					if path == "github.com/Kuddev/sinapis/internal/"+layer {
						t.Errorf("%s bypasses API with %s", entry.Name(), path)
					}
				}
			}
		}
	}
}
