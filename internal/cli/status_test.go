package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	pb "github.com/Kuddev/sinapis/api/sinapis/v1"
	"github.com/Kuddev/sinapis/internal/testfixture"
	"github.com/Kuddev/sinapis/internal/vm"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"howett.net/plist"
)

func TestFailedSigningFallbackThroughDaemonAndCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			http.NotFound(w, r)
			return
		}
		var q struct {
			ID     uint64
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil || q.Method != "device.info" {
			t.Error("unexpected guest operation", q, err)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": q.ID, "result": map[string]string{"ios_version": "27.0"}})
	}))
	defer server.Close()
	root, stoppedID := startDiskDaemon(t, t.TempDir(), t.TempDir())
	lib := vm.Library{Root: root}
	spec, err := lib.Read(stoppedID)
	if err != nil {
		t.Fatal(err)
	}
	spec.Endpoint = server.URL
	if _, err := lib.Update(spec); err != nil {
		t.Fatal(err)
	}
	// The stopped native VM no longer owns its bridge. A separately
	// registered external endpoint may now reuse that address.
	bound, err := lib.Create(vm.Spec{Name: "bound", Engine: "vphone-linux", Directory: t.TempDir(),
		Runtime: t.TempDir(), Endpoint: server.URL, CID: spec.CID + 1})
	if err != nil {
		t.Fatal(err)
	}
	id := bound.ID
	t.Setenv("SINAPIS_DATA_DIR", root)
	t.Setenv("SINAPIS_IPA_FALLBACK_SIGNER", filepath.Join(t.TempDir(), "private-signer"))
	t.Setenv("SINAPIS_AUTO_COMPACT", "1")
	src := testfixture.File(t, testfixture.Archive(t,
		testfixture.Entry{Name: "Payload/Example.app/Info.plist", Data: testfixture.Plist(t, testfixture.Metadata(), plist.BinaryFormat)},
		testfixture.Entry{Name: "Payload/Example.app/Example", Data: testfixture.UnsignedMachO()},
	))
	run := func(fail bool, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		err := Run(t.Context(), args, &out, io.Discard)
		if (err != nil) != fail || bytes.Contains(out.Bytes(), []byte("private-signer")) || bytes.Contains(out.Bytes(), []byte(src)) {
			t.Fatal(args, err, out.String())
		}
		return out.Bytes()
	}
	list := func() *pb.Snapshot {
		t.Helper()
		var msg pb.Update
		if err := protojson.Unmarshal(run(false, "--json", "vm", "list", "--no-start"), &msg); err != nil {
			t.Fatal(err)
		}
		return msg.Snapshot
	}
	if s := list(); !s.AutoCompact || !s.IpaSigningFallbackConfigured || len(s.RecentIpaSigningFallbacks) != 0 {
		t.Fatal(s)
	}
	var install pb.Update
	if err := protojson.Unmarshal(run(true, "--json", "ios", "install", "--endpoint", server.URL, src), &install); err != nil {
		t.Fatal(err)
	}
	a := install.IpaSigningFallback
	if install.Error == "" || a == nil || a.Reason != "unsigned" || a.Outcome != "failed" || a.AdHocSigned || a.Installed || a.VmId != id || a.BundleId != "dev.sinapis.example" {
		t.Fatal(&install)
	}
	if h := list().RecentIpaSigningFallbacks; len(h) != 1 || !proto.Equal(h[0], a) {
		t.Fatal(h)
	}
	var stopped pb.VM
	if err := protojson.Unmarshal(run(false, "--json", "vm", "status", "--no-start", stoppedID), &stopped); err != nil || stopped.Endpoint != "" || stopped.LastIpaSigningFallback != nil {
		t.Fatal("stale native endpoint claimed install", &stopped, err)
	}
	var status pb.VM
	if err := protojson.Unmarshal(run(false, "--json", "vm", "status", "--no-start", id), &status); err != nil || !proto.Equal(status.LastIpaSigningFallback, a) {
		t.Fatal(&status, err)
	}
	var plain vmStatus
	if err := json.Unmarshal(run(false, "vm", "status", "--no-start", id), &plain); err != nil || plain.LastIPASigningFallback == nil || plain.LastIPASigningFallback.Reason != a.Reason {
		t.Fatal(plain, err)
	}
}
