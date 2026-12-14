package scheduler

import (
	"testing"
	"testing/fstest"
)

func TestCgroupMemoryForVMAdmission(t *testing.T) {
	const membership = "1:cpu:/unrelated\n0::/dev/session\n"
	root := fstest.MapFS{
		"dev/session/memory.max": {Data: []byte("max\n")},
		"dev/memory.max":         {Data: []byte("12884901888\n")},
		"dev/memory.current":     {Data: []byte("11811160064\n")},
		"dev/memory.stat":        {Data: []byte("file 10737418240\nshmem 9663676416\ninactive_file 536870912\nfile_dirty 134217728\nfile_writeback 134217728\n")},
	}
	available := func() (uint64, error) {
		return availableInCgroup(root, membership, 10<<30)
	}
	free, err := available()
	if err != nil || free != 1280<<20 {
		t.Fatalf("parent budget = %d, %v", free, err)
	}
	a := Admission{Available: available}
	if _, err := a.Reserve("ios", 4<<30, Foreground, false); err == nil {
		t.Fatal("admitted VM beyond parent slice limit")
	}
	root["dev/session/memory.max"].Data = []byte("536870912")
	root["dev/session/memory.current"] = &fstest.MapFile{Data: []byte("134217728")}
	if free, err := available(); err != nil || free != 384<<20 {
		t.Fatalf("child budget = %d, %v", free, err)
	}
	root["dev/session/memory.current"].Data = []byte("536870913")
	if free, err := available(); err != nil || free != 0 {
		t.Fatalf("over limit = %d, %v", free, err)
	}
}

func TestCgroupMemoryBounds(t *testing.T) {
	for _, tt := range []struct {
		name, membership, limit, used string
		want                          uint64
		fail                          bool
	}{
		{"host smaller", "0::/", "900", "50", 400, false},
		{"no controller", "1:memory:/group", "", "", 400, false},
		{"unlimited", "0::/a", "max", "", 400, false},
		{"namespace root", "0::/", "600", "500", 100, false},
		{"hidden parent", "0::/../../outside", "600", "500", 100, false},
		{"invalid limit", "0::/", "invalid", "0", 0, true},
		{"unknown charge", "0::/", "300", "", 0, true},
		{"invalid charge", "0::/", "300", "-1", 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fstest.MapFS{}
			if tt.limit != "" {
				root["memory.max"] = &fstest.MapFile{Data: []byte(tt.limit)}
			}
			if tt.used != "" {
				root["memory.current"] = &fstest.MapFile{Data: []byte(tt.used)}
			}
			free, err := availableInCgroup(root, tt.membership, 400)
			if (err != nil) != tt.fail || free != tt.want {
				t.Fatalf("budget = %d, %v", free, err)
			}
		})
	}
}

func TestReclaimableFile(t *testing.T) {
	for _, stat := range []string{
		"file 2048\nshmem 2048\n",
		"inactive_file 16\nfile_dirty 32\n",
		"inactive_file 128\nfile_dirty 64\nfile_writeback 96\n",
		"inactive_file 128\nfile_dirty bad\n",
	} {
		if n := reclaimableFile([]byte(stat)); n != 0 {
			t.Errorf("credited %d bytes from %q", n, stat)
		}
	}
}
