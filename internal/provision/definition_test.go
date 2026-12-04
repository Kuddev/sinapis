package provision

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

func TestRecipeDAGAndFrozenCheckpoint(t *testing.T) {
	d := Definition{Schema: "recipe.v1", ID: "ios-test", HostOS: []string{"any"}, HostArch: []string{"any"}, Steps: []RecipeStep{{ID: "restore", Name: "Restore", Type: "engine.run", Operation: "restore", Needs: []string{"verify"}}, {ID: "download", Name: "Download", Type: "download"}, {ID: "verify", Name: "Verify", Type: "verify", Needs: []string{"download"}}}}
	ordered, err := d.Ordered()
	if err != nil || ordered[0].ID != "download" || ordered[2].ID != "restore" {
		t.Fatal(ordered, err)
	}
	s, r := testTask(t)
	custom, err := s.CreateRecipe(context.Background(), r.Request, d)
	if err != nil {
		t.Fatal(err)
	}
	var executed []string
	result, err := s.Run(context.Background(), custom.Task.ID, driverFunc(func(_ context.Context, _ Record, id string, _ func(uiapi.Step)) error {
		executed = append(executed, id)
		return nil
	}), nil)
	if err != nil || result.Task.State != "completed" || strings.Join(executed, ",") != "download,verify,restore" {
		t.Fatal(executed, err)
	}
	path, _ := s.path(custom.Task.ID)
	data, _ := os.ReadFile(path)
	data = []byte(strings.Replace(string(data), `"operation":"restore"`, `"operation":"shell"`, 1))
	os.WriteFile(path, data, 0600)
	if _, err = s.Read(custom.Task.ID); err == nil {
		t.Fatal("changed recipe reused completed checkpoints")
	}
	d.Steps[1].Needs = []string{"restore"}
	if _, err = d.Ordered(); err == nil {
		t.Fatal("cycle accepted")
	}
}
