package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Kuddev/sinapis/internal/vm"
)

func TestNamedSnapshotInventory(t *testing.T) {
	const name = "sinapis-warm-1"
	const state = `{"name":"sinapis-warm-1","vm-state-size":42,"date-sec":10}`
	const disk = `{"name":"sinapis-warm-1","date-sec":10}`
	const other = `{"name":"other","date-sec":11}`
	for _, tc := range []struct {
		root, vars string
		want       int64
	}{
		{state, disk, 42},
		{state, "", 0},
		{state + "," + disk, "", 0}, // The drive count alone looks complete.
		{state, state, 0},
		{state, strings.Replace(disk, "10", "11", 1), 0},
		{state, strings.Replace(disk, `"date-sec":10`, `"date-sec":10,"date-nsec":1000000000`, 1), 0},
		{state, strings.Replace(disk, `"date-sec":10`, `"date-sec":10,"vm-state-size":-1`, 1), 0},
	} {
		data := fmt.Appendf(nil, `[{"inserted":{"image":{"snapshots":[%s,%s]}}},{"inserted":{"image":{"snapshots":[%s]}}}]`, other, tc.root, tc.vars)
		list, err := matchingSnapshots(data, vm.MacOSARM64, name)
		if err != nil || len(list) != 1 || list[0].Name != name || list[0].WarmSlot != 1 || list[0].VMStateBytes != tc.want {
			t.Fatalf("disks %s: %v, %v", data, list, err)
		}
	}
	if _, err := matchingSnapshots([]byte("null"), vm.MacOSARM64, name); err == nil {
		t.Fatal("null inventory would allow overwriting an existing tag")
	}
}

func TestNamedSnapshotAllocations(t *testing.T) {
	var entries []string
	for i := range 64 {
		entries = append(entries, fmt.Sprintf(`{"name":"tag-%d","vm-state-size":42,"date-sec":%d}`, i, i))
	}
	data := fmt.Appendf(nil, `[{"inserted":{"image":{"snapshots":[%s]}}}]`, strings.Join(entries, ","))
	full := testing.AllocsPerRun(10, func() {
		list, err := snapshotInventory(data, vm.IOSARM64)
		if err != nil || len(list) != 64 || list[0].Name != "tag-63" {
			t.Fatal(list, err)
		}
	})
	named := testing.AllocsPerRun(10, func() {
		list, err := matchingSnapshots(data, vm.IOSARM64, "tag-5")
		if err != nil || len(list) != 1 || list[0].Name != "tag-5" {
			t.Fatal(list, err)
		}
	})
	t.Logf("64 tags, allocations per inventory: full %.0f, named %.0f", full, named)
	if named >= full {
		t.Fatal("single-tag operation built the full inventory")
	}
}

type snapshotDeadlineConn struct {
	net.Conn
	deadline time.Time
}

func (c *snapshotDeadlineConn) SetDeadline(d time.Time) error {
	c.deadline = d
	return nil
}

func TestSnapshotQueryBudgets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	conn := &snapshotDeadlineConn{}
	replies := strings.NewReader(`{"id":1,"return":[]}
		{"id":2,"return":""}
		{"id":3,"return":[{"inserted":{"image":{"snapshots":[{"name":"tag","vm-state-size":42}]}}}]}
		{"id":4,"return":null}`)
	m := &monitor{conn: conn, encoder: json.NewEncoder(io.Discard), decoder: json.NewDecoder(replies)}
	for _, want := range []int{0, 1} {
		list, err := m.blockSnapshots(ctx, vm.IOSARM64, "tag")
		if err != nil || len(list) != want || time.Until(conn.deadline) > 5*time.Second {
			t.Fatalf("query %d: %v, %v, deadline %v", want, list, err, conn.deadline)
		}
		if want == 0 {
			deadline, _ := ctx.Deadline()
			if err := m.hmpSnapshot(ctx, "savevm", "tag"); err != nil || conn.deadline != deadline {
				t.Fatal("save did not receive the remaining budget", err)
			}
		}
	}
	if err := m.hmpSnapshot(ctx, "loadvm", "tag"); err == nil {
		t.Fatal("accepted null restore response")
	}
	cancel()
	if err := m.hmpSnapshot(ctx, "loadvm", "tag"); !errors.Is(err, context.Canceled) || m.sequence != 4 {
		t.Fatal("sent mutation after cancellation", err)
	}
}
