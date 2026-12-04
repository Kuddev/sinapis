package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kuddev/sinapis/internal/uiapi"
)

type memorySecrets struct {
	values map[string]string
	fail   bool
}

func (m *memorySecrets) Set(k, v string) error {
	if m.fail {
		return errors.New("locked")
	}
	m.values[k] = v
	return nil
}
func (m *memorySecrets) Get(k string) (string, error) {
	v, ok := m.values[k]
	if !ok || m.fail {
		return "", errors.New("missing")
	}
	return v, nil
}
func (m *memorySecrets) Delete(k string) error { delete(m.values, k); return nil }
func TestNetworkCredentialsStayInVaultAndOutOfSnapshots(t *testing.T) {
	root := t.TempDir()
	vault := &memorySecrets{values: map[string]string{}}
	s := New(root)
	s.Secrets = vault
	snap, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings := snap.Settings
	settings.Proxy = "http://user:secret@127.0.0.1:8080?token=hidden"
	event, err := s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &settings}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(event.Snapshot.Settings.Proxy, "secret") || strings.Contains(event.Snapshot.Settings.Proxy, "hidden") {
		t.Fatal("snapshot leaked credentials")
	}
	data, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"user:", "secret@", "token=hidden"} {
		if strings.Contains(string(data), value) {
			t.Fatal("plaintext credentials saved")
		}
	}
	loaded, err := s.loadSettings()
	if err != nil || loaded.Proxy != settings.Proxy {
		t.Fatal("backend credential unavailable", err)
	}
	draft := event.Snapshot.Settings
	draft.Language = "en"
	if _, err = s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &draft}, nil); err != nil {
		t.Fatal(err)
	}
	loaded, err = s.loadSettings()
	if err != nil || loaded.Proxy != settings.Proxy || len(vault.values) != 1 {
		t.Fatal("ordinary settings save lost credential", err)
	}
	draft.Proxy = ""
	if _, err = s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &draft}, nil); err != nil {
		t.Fatal(err)
	}
	if len(vault.values) != 0 {
		t.Fatal("removed proxy credential retained")
	}
}
func TestUnavailableVaultNeverWritesPlaintext(t *testing.T) {
	root := t.TempDir()
	s := New(root)
	s.Secrets = &memorySecrets{values: map[string]string{}, fail: true}
	snap, err := s.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings := snap.Settings
	settings.Proxy = "http://user:secret@127.0.0.1:8080"
	if _, err = s.Run(context.Background(), uiapi.Request{Action: "settings.save", Settings: &settings}, nil); err == nil {
		t.Fatal("locked vault accepted")
	}
	if _, err = os.Stat(filepath.Join(root, "settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("settings written despite vault failure")
	}
}
