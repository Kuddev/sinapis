package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/Kuddev/sinapis/internal/secrets"
	"github.com/Kuddev/sinapis/internal/uiapi"
)

func (s *Service) secretStore() secrets.Store {
	if s.Secrets != nil {
		return s.Secrets
	}
	return secrets.System{}
}
func publicURL(value string) string {
	u, err := url.Parse(value)
	if err != nil {
		return value
	}
	if u.User == nil && u.RawQuery == "" {
		return value
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	return u.String()
}
func publicSettings(s uiapi.Settings) uiapi.Settings {
	s.Proxy = publicURL(s.Proxy)
	s.Mirror = publicURL(s.Mirror)
	return s
}
func (s *Service) protect(value *string, reference *string, previousValue, previousReference string) error {
	redacted := publicURL(*value)
	if redacted == *value {
		if *value == previousValue {
			*reference = previousReference
		}
		return nil
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	id := "sp-" + hex.EncodeToString(nonce[:])
	if err := s.secretStore().Set(id, *value); err != nil {
		return errors.New("系统钥匙串不可用，含凭据的网络设置尚未保存")
	}
	*value, *reference = redacted, id
	return nil
}
func (s *Service) reveal(value *string, reference string) error {
	if reference == "" {
		return nil
	}
	if len(reference) != 35 || reference[:3] != "sp-" {
		return errors.New("invalid credential reference")
	}
	if _, err := hex.DecodeString(reference[3:]); err != nil {
		return errors.New("invalid credential reference")
	}
	secret, err := s.secretStore().Get(reference)
	if err != nil {
		return errors.New("无法从系统钥匙串读取网络凭据")
	}
	if publicURL(secret) != *value {
		return errors.New("credential reference does not match configured endpoint")
	}
	*value = secret
	return nil
}
func (s *Service) prepareSecrets(stored *diskSettings, previous diskSettings) error {
	if err := s.protect(&stored.Proxy, &stored.ProxySecret, previous.Proxy, previous.ProxySecret); err != nil {
		return err
	}
	if err := s.protect(&stored.Mirror, &stored.MirrorSecret, previous.Mirror, previous.MirrorSecret); err != nil {
		if stored.ProxySecret != "" && stored.ProxySecret != previous.ProxySecret {
			s.secretStore().Delete(stored.ProxySecret)
		}
		return err
	}
	return nil
}
func (s *Service) writeSettings(ctx context.Context, root string, stored diskSettings) error {
	data, err := json.MarshalIndent(settingsFile{Version: 1, Settings: &stored}, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > maxSettingsBytes {
		return errors.New("settings exceed size limit")
	}
	return atomicWrite(ctx, filepath.Join(root, "settings.json"), append(data, '\n'))
}
func previousSettings(root string) (diskSettings, error) {
	path := filepath.Join(root, "settings.json")
	stat, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return diskSettings{}, nil
	}
	if err != nil {
		return diskSettings{}, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxSettingsBytes {
		return diskSettings{}, errors.New("invalid previous settings")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return diskSettings{}, err
	}
	var previous settingsFile
	if err = json.Unmarshal(data, &previous); err != nil {
		return diskSettings{}, err
	}
	if previous.Version != 1 || previous.Settings == nil {
		return diskSettings{}, errors.New("invalid previous settings")
	}
	return *previous.Settings, nil
}
