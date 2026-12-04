package cli

import "testing"

func TestBridgeListenerBoundaries(t *testing.T) {
	for _, address := range []string{"0.0.0.0:1339", ":1339", "localhost:1339", "192.168.1.2:1339", "[::]:1339"} {
		if l, err := loopbackListener(address); err == nil {
			l.Close()
			t.Fatalf("accepted %s", address)
		}
	}
	l, err := loopbackListener("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
