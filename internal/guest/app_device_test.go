package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAppDeviceFreshFacts(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/health" || r.Method != http.MethodGet {
			t.Error("unexpected full snapshot", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		data := map[string]any{"status": "ok", "api_version": 1, "name": "vphoned", "instance": "first", "binary_hash": Vphoned2171SHA256, "ios": "26.6.2", "capabilities": []string{"ipa_install", "arm64e"}}
		if n > 1 {
			data["instance"] = "second"
			data["binary_hash"] = "patched"
			// The second instance itself can be restored or replaced at the same endpoint.
			v := fmt.Sprintf("27.%d.0", n)
			data["ios"] = v
			data["sinapis_device"] = map[string]any{"ios_version": v, "device_capabilities": map[string]bool{"gps": n == 2}}
		}
		json.NewEncoder(w).Encode(data)
	}))
	defer srv.Close()
	client, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for i, want := range []string{"26.6.2", "27.2.0", "27.3.0"} {
		data, err := client.AppDeviceInfo(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		v, caps, err := DecodeAppDevice(data)
		gps, reported := caps["gps"]
		if err != nil || v != want || caps["arm64e"] || reported != (i != 0) || gps != (i == 1) {
			t.Fatal(i, string(data), err)
		}
	}
	if v, err := (VphonedControl{client}).Version(t.Context()); err != nil || v.Version != "27.4.0" || calls.Load() != 4 {
		t.Fatal(v, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.AppDeviceInfo(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAppDeviceLegacyAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     int
		body     string
		fallback bool
	}{
		{"legacy", 200, `{"status":"ok","name":"vphoned","api_version":1,"instance":"live","ios":"26.0","binary_hash":"different"}`, true},
		{"missing", 404, "", true},
		{"denied", 403, "", false},
		{"busy", 503, "", false},
		{"not ready", 200, `{"status":"starting"}`, false},
		{"conflict", 200, `{"status":"ok","name":"vphoned","api_version":1,"instance":"a","ios":"26","sinapis_device":{"ios_version":"27"}}`, false},
		{"bad caps", 200, `{"status":"ok","name":"vphoned","api_version":1,"instance":"a","ios":"26","sinapis_device":{"ios_version":"26","device_capabilities":3}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var full atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/health" {
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.body)
					return
				}
				var msg struct{ Method string }
				if err := json.NewDecoder(r.Body).Decode(&msg); err != nil || msg.Method != "device.info" {
					t.Error(msg, err)
				}
				full.Add(1)
				fmt.Fprint(w, `{"result":{"ios_version":"26.0","device_capabilities":{"gps":false}}}`)
			}))
			defer srv.Close()
			client, err := New(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			data, err := client.AppDeviceInfo(t.Context())
			if !tc.fallback {
				if err == nil || full.Load() != 0 {
					t.Fatal(string(data), full.Load())
				}
				return
			}
			if err != nil || full.Load() != 1 {
				t.Fatal(err, full.Load())
			}
			_, caps, err := DecodeAppDevice(data)
			if have, ok := caps["gps"]; err != nil || !ok || have {
				t.Fatal(caps, err)
			}
		})
	}
}

func TestVphonedLiveScreen(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			Method string
			ID     uint64
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
			return
		}
		n := calls.Add(1)
		if (n == 4 || n == 6) && msg.Method == "device.info" {
			fmt.Fprint(w, `{"result":{"screen_width":393,"screen_height":852}}`)
			return
		}
		if msg.Method != "device.screen" {
			t.Error(msg.Method)
			http.NotFound(w, r)
			return
		}
		if n >= 5 {
			w.WriteHeader(http.StatusBadRequest)
		}
		switch n {
		case 1:
			fmt.Fprint(w, `{"result":{"width":393,"height":852}}`)
		case 2:
			fmt.Fprint(w, `{"result":{"width":852,"height":393}}`)
		case 3, 5:
			fmt.Fprintf(w, `{"id":%d,"error":{"code":"not_found"}}`, msg.ID)
		case 7:
			fmt.Fprintf(w, `{"id":%d,"error":{"code":"not_found"}}`, msg.ID+1)
		case 8:
			fmt.Fprintf(w, `{"id":%d,"result":{"width":11,"height":22}}`, msg.ID)
		default:
			fmt.Fprintf(w, `{"id":%d,"error":{"code":"unavailable"}}`, msg.ID)
		}
	}))
	defer srv.Close()
	client, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c := VphonedControl{client}
	for _, w := range []int{393, 852, 393, 393} {
		if got, err := c.Resolution(t.Context()); err != nil || got.Width != w {
			t.Fatal(got, err)
		}
	}
	for n := int32(7); n <= 9; n++ {
		if _, err := c.Resolution(t.Context()); err == nil || calls.Load() != n {
			t.Fatal(calls.Load(), err)
		}
	}
}
