package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

func Handler(manager *Manager) http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(value)
	}
	fail := func(w http.ResponseWriter, err error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]string{"status": "ok", "service": "sinapis"})
	})
	mux.HandleFunc("GET /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		records, err := manager.List()
		if err != nil {
			fail(w, err)
			return
		}
		write(w, records)
	})
	mux.HandleFunc("POST /v1/vms", func(w http.ResponseWriter, r *http.Request) {
		var spec vm.Spec
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&spec); err != nil {
			fail(w, err)
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			fail(w, errors.New("请求只能包含一个 JSON 对象"))
			return
		}
		spec, err := manager.Create(spec)
		if err != nil {
			fail(w, err)
			return
		}
		write(w, spec)
	})
	mux.HandleFunc("POST /v1/vms/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		record, err := manager.Start(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		write(w, record)
	})
	mux.HandleFunc("POST /v1/vms/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		record, err := manager.Stop(ctx, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		write(w, record)
	})
	mux.HandleFunc("GET /v1/vms/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		data, err := manager.Log(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		write(w, map[string]string{"log": string(data)})
	})
	for _, action := range []string{"pause", "resume"} {
		mux.HandleFunc("POST /v1/vms/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			record, err := manager.SetPaused(ctx, r.PathValue("id"), action == "pause")
			if err != nil {
				fail(w, err)
				return
			}
			write(w, record)
		})
	}
	mux.HandleFunc("POST /v1/vms/{id}/resume-unlock", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		record, status, err := manager.setPausedWithUnlock(ctx, r.PathValue("id"), false, true)
		if record.State != "starting" && record.State != "running" {
			fail(w, err)
			return
		}
		reply := map[string]any{
			"record": record,
			"status": status,
		}
		if err != nil {
			reply["error"] = err.Error()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(reply)
			return
		}
		write(w, reply)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Host != "sinapis" {
			http.Error(w, "local IPC only", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func Serve(ctx context.Context, root string) error {
	if root == "" {
		var err error
		root, err = vm.DefaultRoot()
		if err != nil {
			return err
		}
	}
	var err error
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(filepath.Join(root, "daemon.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	listener, cleanup, err := listen(root)
	if err != nil {
		return err
	}
	defer cleanup()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	server := &http.Server{Handler: Handler(NewManager(root)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 64 << 10}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			server.Close()
			return err
		}
		<-done
		return nil
	}
}

func decodeResponse(resp *http.Response, target any) error {
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	if err != nil {
		return err
	}
	if len(data) > 4<<20 {
		return errors.New("daemon 响应超过上限")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("daemon HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if target == nil {
		return nil
	}
	return json.Unmarshal(data, target)
}
