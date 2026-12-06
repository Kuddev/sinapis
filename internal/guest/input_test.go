package guest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNativeTouchscreenRequiresAnIntegratedDigitizer(t *testing.T) {
	for _, tc := range []struct {
		name, result string
		ready, fail  bool
	}{
		{"keyboard only", `{"available":true,"services":[{"Product":"QEMU USB Keyboard","PrimaryUsagePage":1,"PrimaryUsage":6}]}`, false, false},
		{"virtual sensor", `{"available":true,"services":[{"Product":"VPhone Gyroscope","VendorID":"VendorID","PrimaryUsagePage":65280,"PrimaryUsage":9}]}`, false, false},
		{"integrated touch", `{"available":true,"services":[{"Product":"Virtual USB Touch Screen","PrimaryUsagePage":13,"PrimaryUsage":4,"DisplayIntegrated":true}]}`, true, false},
		{"external digitizer", `{"available":true,"services":[{"Product":"Virtual USB Touch Screen","PrimaryUsagePage":13,"PrimaryUsage":4}]}`, false, false},
		{"empty services", `{"available":true,"services":[]}`, false, false},
		{"missing services", `{"available":true}`, false, true},
		{"unavailable", `{"available":false,"services":[]}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var call struct {
					ID     uint64
					Method string
				}
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					t.Error(err)
					return
				}
				if call.Method != "device.input_devices" {
					t.Error(call.Method)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": call.ID, "result": json.RawMessage(tc.result)})
			}))
			defer server.Close()
			client, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ready, err := client.NativeTouchscreenReady(context.Background())
			if ready != tc.ready || (err != nil) != tc.fail {
				t.Fatalf("ready=%v, error=%v", ready, err)
			}
		})
	}
}
