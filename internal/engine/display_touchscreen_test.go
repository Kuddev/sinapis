package engine

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"testing"
)

func TestTouchscreenReconnectPreservesTheBuiltInPort(t *testing.T) {
	for _, tc := range []struct {
		name, port          string
		mask                uint32
		wantDelete, wantAdd bool
	}{
		{"failed default", "2.1", 1, true, true},
		{"leave other touchscreen", "3.1", 1, false, true},
		{"refuse removable hub", "2.1", 0, false, false},
		{"resume after unplug", "", 1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deleted, added := false, false
			serverDone := make(chan struct{})
			qmp := streamFixture(t, func(conn net.Conn, dec *json.Decoder) {
				defer close(serverDone)
				for {
					var req struct {
						Execute   string
						Arguments map[string]any
						ID        uint64
					}
					if dec.Decode(&req) != nil {
						return
					}
					var result any = map[string]any{}
					switch req.Execute {
					case "qom-list":
						children := []qomChild{}
						if req.Arguments["path"] == "/machine/unattached" {
							children = append(children, qomChild{Name: "hub", Type: "child<usb-hub>"}, qomChild{Name: "keyboard", Type: "child<usb-kbd>"})
							if tc.port != "" && !deleted {
								children = append(children, qomChild{Name: "touch", Type: "child<usb-touchscreen>"})
							}
						}
						result = children
					case "qom-get":
						if req.Arguments["property"] == "nonremovable" {
							result = tc.mask
						} else if req.Arguments["path"] == "/machine/unattached/hub" {
							result = "2"
						} else {
							result = tc.port
						}
					case "device_del":
						if req.Arguments["id"] != "/machine/unattached/touch" {
							t.Error("unexpected unplug", req.Arguments)
						}
						deleted = true
					case "device_add":
						want := map[string]any{"driver": "usb-touchscreen", "id": "sinapis-touchscreen", "bus": "usb-bus.0", "port": "2.1"}
						if !reflect.DeepEqual(req.Arguments, want) {
							t.Error("wrong replacement topology", req.Arguments)
						}
						added = true
					default:
						t.Error(req.Execute)
					}
					json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "return": result})
				}
			})
			s := &NativeDisplay{qmp: qmp, ctx: context.Background()}
			err := s.ReconnectTouchscreen(context.Background())
			if (err == nil) != tc.wantAdd {
				t.Fatal(err)
			}
			qmp.close()
			<-serverDone
			if deleted != tc.wantDelete || added != tc.wantAdd {
				t.Fatalf("deleted/added = %v/%v", deleted, added)
			}
		})
	}
}
