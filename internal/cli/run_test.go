package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/Kuddev/sinapis/internal/testfixture"
	"howett.net/plist"
)

func TestInspectAndInvalidArguments(t *testing.T) {
	var out, stderr bytes.Buffer
	path := testfixture.File(t, testfixture.IPA(t, plist.XMLFormat))
	if err := Run(context.Background(), []string{"ipa", "inspect", path}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["bundle_id"] != "dev.sinapis.example" {
		t.Fatalf("wrong metadata: %s", out.String())
	}
	for _, args := range [][]string{{"ios", "install"}, {"ios", "health", "unexpected"}, {"ios", "launch", "bad/id"}, {"ios", "health", "--timeout", "0"}} {
		if err := Run(context.Background(), args, &out, &stderr); err == nil {
			t.Fatalf("accepted invalid arguments: %v", args)
		}
	}
}
