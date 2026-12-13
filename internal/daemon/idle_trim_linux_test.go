package daemon

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestColdRanges(t *testing.T) {
	const maps = `1000-3000 rw-p 00000000 00:00 0
3000-4000 rw-p 00000000 00:00 0 [heap]
4000-8000 rw-s 00000000 00:01 123 /memfd:sinapis-guest-ram (deleted)
8000-9000 rw-s 00000000 00:01 124 /memfd:display (deleted)
9000-a000 rw-p 00000000 08:01 125 /disk
a000-b000 rwxp 00000000 00:00 0
b000-c000 r--p 00000000 00:00 0
c000-b000 rw-p 00000000 00:00 0
invalid rw-p 00000000 00:00 0
`
	want := []unix.RemoteIovec{{Base: 0x1000, Len: 0x2000}, {Base: 0x3000, Len: 0x1000}, {Base: 0x4000, Len: 0x4000}}
	if got := coldRanges(strings.NewReader(maps)); !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
