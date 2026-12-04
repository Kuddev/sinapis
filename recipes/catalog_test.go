package recipes

import (
	"strings"
	"testing"
)

func TestBuiltinsArePinned(t *testing.T) {
	r, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(r) < 2 {
		t.Fatal("missing runtimes")
	}
	for _, recipe := range r {
		for _, a := range recipe.Artifacts {
			if a.Size <= 0 || len(a.SHA256) != 64 {
				t.Fatal("unverified artifact")
			}
		}
	}
}
func TestRejectUnknownFieldsAndIncompleteHash(t *testing.T) {
	for _, text := range []string{`id="x"
name="x"
typo="bad"
`, `id="x"
name="x"
[[artifacts]]
id="x"
urls=["https://example.com/a"]
sha256="bad"
`} {
		if _, err := Decode(strings.NewReader(text)); err == nil {
			t.Fatal("accepted invalid recipe")
		}
	}
}
