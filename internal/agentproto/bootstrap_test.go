package agentproto

import "testing"

func TestBootstrapBinding(t *testing.T) {
	good := VSockBootstrap(42)
	if err := good.ValidateVSock(42); err != nil {
		t.Fatal(err)
	}
	for _, cid := range []uint32{0, 1, 2, ^uint32(0)} {
		if VSockBootstrap(cid).ValidateVSock(cid) == nil {
			t.Fatal(cid)
		}
	}
	for i := range 4 {
		b := good
		switch i {
		case 0:
			b.Port++
		case 1:
			b.Protocol = "v2"
		case 2:
			b.Transport = "http"
		case 3:
			b.CID++
		}
		if b.ValidateVSock(42) == nil {
			t.Fatal(b)
		}
	}
}
