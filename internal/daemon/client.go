package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
	"github.com/Kuddev/sinapis/internal/vm"
)

type Client struct {
	Root string
	http *http.Client
}

func NewClient(root string) (*Client, error) {
	if root == "" {
		var err error
		root, err = vm.DefaultRoot()
		if err != nil {
			return nil, err
		}
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, root) }, MaxResponseHeaderBytes: 64 << 10, IdleConnTimeout: 30 * time.Second}
	return &Client{Root: root, http: &http.Client{Transport: transport, Timeout: 75 * time.Second}}, nil
}
func (c *Client) Close() { c.http.CloseIdleConnections() }
func (c *Client) request(ctx context.Context, method, path string, body, target any) error {
	var data []byte
	if body != nil {
		var err error
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://sinapis"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	return decodeResponse(resp, target)
}
func (c *Client) Health(ctx context.Context) error {
	var reply struct{ Status, Service string }
	if err := c.request(ctx, "GET", "/v1/health", nil, &reply); err != nil {
		return err
	}
	if reply.Status != "ok" || reply.Service != "sinapis" {
		return errors.New("IPC 端点不是 Sinapis daemon")
	}
	return nil
}
func (c *Client) List(ctx context.Context) ([]vm.Record, error) {
	var r []vm.Record
	err := c.request(ctx, "GET", "/v1/vms", nil, &r)
	return r, err
}
func (c *Client) Create(ctx context.Context, spec vm.Spec) (vm.Spec, error) {
	var r vm.Spec
	err := c.request(ctx, "POST", "/v1/vms", spec, &r)
	return r, err
}
func (c *Client) Start(ctx context.Context, id string) (vm.Record, error) {
	var r vm.Record
	if _, err := (vm.Library{}).Directory(id); err != nil {
		return r, err
	}
	err := c.request(ctx, "POST", "/v1/vms/"+id+"/start", nil, &r)
	return r, err
}
func (c *Client) Stop(ctx context.Context, id string) (vm.Record, error) {
	var r vm.Record
	if _, err := (vm.Library{}).Directory(id); err != nil {
		return r, err
	}
	err := c.request(ctx, "POST", "/v1/vms/"+id+"/stop", nil, &r)
	return r, err
}

func (c *Client) SetPaused(ctx context.Context, id string, paused bool) (vm.Record, error) {
	var record vm.Record
	if _, err := (vm.Library{}).Directory(id); err != nil {
		return record, err
	}
	action := "resume"
	if paused {
		action = "pause"
	}
	err := c.request(ctx, "POST", "/v1/vms/"+id+"/"+action, nil, &record)
	return record, err
}

// ResumeUnlock explicitly requests the 4-phase resume+unlock flow without
// modifying ordinary SetPaused(ctx, id, false) semantics (E04).
func (c *Client) ResumeUnlock(ctx context.Context, id string) (vm.Record, ResumeUnlockStatus, error) {
	if _, err := (vm.Library{}).Directory(id); err != nil {
		return vm.Record{}, ResumeUnlockStatus{}, err
	}
	var reply struct {
		Record vm.Record          `json:"record"`
		Status ResumeUnlockStatus `json:"status"`
		Error  string             `json:"error"`
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://sinapis/v1/vms/"+id+"/resume-unlock", nil)
	if err != nil {
		return vm.Record{}, ResumeUnlockStatus{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return vm.Record{}, ResumeUnlockStatus{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	if err != nil {
		return vm.Record{}, ResumeUnlockStatus{}, err
	}
	if len(data) > 4<<20 {
		return vm.Record{}, ResumeUnlockStatus{}, errors.New("daemon 响应超过上限")
	}
	_ = json.Unmarshal(data, &reply)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if reply.Error != "" {
			return reply.Record, reply.Status, errors.New(reply.Error)
		}
		return reply.Record, reply.Status, fmt.Errorf("daemon HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return reply.Record, reply.Status, nil
}
func (c *Client) Log(ctx context.Context, id string) (string, error) {
	if _, err := (vm.Library{}).Directory(id); err != nil {
		return "", err
	}
	var r struct {
		Log string `json:"log"`
	}
	err := c.request(ctx, "GET", "/v1/vms/"+id+"/log", nil, &r)
	return r.Log, err
}

// Ensure starts an independent daemon only when the configured IPC is absent.
func (c *Client) Ensure(ctx context.Context) error {
	probe, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	err := c.Health(probe)
	cancel()
	if err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.Root, 0700); err != nil {
		return err
	}
	startup, err := filelock.Acquire(filepath.Join(c.Root, "startup.lock"))
	if errors.Is(err, filelock.ErrBusy) {
		// Another client owns the spawn. Wait for its health response.
		return waitForDaemon(ctx, c.Health)
	}
	if err != nil {
		return fmt.Errorf("daemon 正在启动，请重试：%w", err)
	}
	defer startup.Close()
	probe, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
	err = c.Health(probe)
	cancel()
	if err == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(c.Root, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "daemon", "--data-dir", c.Root)
	cmd.Stdout, cmd.Stderr = log, log
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return waitForDaemon(ctx, c.Health)
}

func waitForDaemon(ctx context.Context, health func(context.Context) error) error {
	wait, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	delay := 10 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-wait.Done():
			if err := ctx.Err(); err != nil {
				return err
			}
			return errors.New("daemon 未在 5 秒内就绪，请查看 daemon.log")
		case <-timer.C:
			probe, cancel := context.WithTimeout(wait, 250*time.Millisecond)
			err := health(probe)
			cancel()
			if err == nil {
				return nil
			}
			delay = min(2*delay, 50*time.Millisecond)
			timer.Reset(delay)
		}
	}
}
