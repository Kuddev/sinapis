// Package signed verifies component and recipe metadata against offline-root
// authorized Ed25519 release keys. Signature checks precede payload use.
package signed

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"
)

const MaxMetadata = 4 << 20

var ErrRollback = errors.New("signed metadata revision rolled back")

type Envelope struct {
	KeyID     string `json:"key_id"`
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}
type Key struct {
	ID         string   `json:"id"`
	Public     []byte   `json:"public"`
	Components []string `json:"components"`
	Channels   []string `json:"channels"`
	NotBefore  int64    `json:"not_before"`
	Expires    int64    `json:"expires"`
}
type Keyset struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      uint64 `json:"revision"`
	Expires       int64  `json:"expires"`
	Keys          []Key  `json:"keys"`
}
type Manifest struct {
	SchemaVersion int        `json:"schema_version"`
	Revision      uint64     `json:"revision"`
	Component     string     `json:"component"`
	Channel       string     `json:"channel"`
	Version       string     `json:"version"`
	Expires       int64      `json:"expires"`
	MinApp        string     `json:"min_app"`
	MaxApp        string     `json:"max_app"`
	Artifacts     []Artifact `json:"artifacts"`
}
type Artifact struct {
	Name   string   `json:"name"`
	OS     string   `json:"os"`
	Arch   string   `json:"arch"`
	SHA256 string   `json:"sha256"`
	Bytes  int64    `json:"bytes"`
	URLs   []string `json:"urls"`
}

func KeyID(key ed25519.PublicKey) string {
	hash := sha256.Sum256(key)
	return hex.EncodeToString(hash[:16])
}
func Decode(data []byte, target any) error {
	if len(data) > MaxMetadata {
		return errors.New("signed metadata exceeds limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("trailing metadata")
	}
	return nil
}
func verify(key []byte, e Envelope) error {
	if len(key) != ed25519.PublicKeySize || e.KeyID != KeyID(key) || len(e.Payload) == 0 || len(e.Payload) > MaxMetadata || len(e.Signature) != ed25519.SignatureSize {
		return errors.New("invalid signature envelope")
	}
	if !ed25519.Verify(key, e.Payload, e.Signature) {
		return errors.New("invalid metadata signature")
	}
	return nil
}
func VerifyKeyset(root ed25519.PublicKey, e Envelope, minimum uint64, now time.Time) (Keyset, error) {
	var result Keyset
	if err := verify(root, e); err != nil {
		return result, err
	}
	if err := Decode(e.Payload, &result); err != nil {
		return Keyset{}, err
	}
	if result.SchemaVersion != 1 || result.Revision == 0 || result.Expires <= now.Unix() || len(result.Keys) > 128 {
		return Keyset{}, errors.New("invalid or expired keyset")
	}
	if result.Revision < minimum {
		return Keyset{}, ErrRollback
	}
	seen := map[string]bool{}
	for _, key := range result.Keys {
		if len(key.Public) != ed25519.PublicKeySize || key.ID != KeyID(key.Public) || seen[key.ID] || key.Expires <= key.NotBefore || key.Expires > result.Expires || len(key.Components) == 0 || len(key.Channels) == 0 {
			return Keyset{}, errors.New("invalid release key")
		}
		seen[key.ID] = true
		for _, component := range key.Components {
			if !validComponent(component) {
				return Keyset{}, errors.New("invalid key component scope")
			}
		}
		for _, channel := range key.Channels {
			if channel != "stable" && channel != "preview" {
				return Keyset{}, errors.New("invalid key channel scope")
			}
		}
	}
	return result, nil
}
func includes(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func validComponent(v string) bool {
	return includes([]string{"application", "engine", "recipe", "agent", "firmware", "plugin"}, v)
}
func VerifyManifest(keys Keyset, e Envelope, component, channel string, minimum uint64, now time.Time) (Manifest, error) {
	var result Manifest
	if keys.SchemaVersion != 1 || keys.Expires <= now.Unix() {
		return result, errors.New("release keyset expired")
	}
	var selected *Key
	for i := range keys.Keys {
		if keys.Keys[i].ID == e.KeyID {
			selected = &keys.Keys[i]
			break
		}
	}
	if selected == nil || now.Unix() < selected.NotBefore || now.Unix() >= selected.Expires || !includes(selected.Components, component) || !includes(selected.Channels, channel) {
		return result, errors.New("release key is not authorized for this component/channel")
	}
	if err := verify(selected.Public, e); err != nil {
		return result, err
	}
	if err := Decode(e.Payload, &result); err != nil {
		return Manifest{}, err
	}
	if result.SchemaVersion != 1 || result.Revision == 0 || result.Component != component || result.Channel != channel || !validComponent(component) || result.Version == "" || len(result.Version) > 128 || result.Expires <= now.Unix() || result.Expires > selected.Expires || len(result.Artifacts) == 0 || len(result.Artifacts) > 128 {
		return Manifest{}, errors.New("invalid or expired component manifest")
	}
	if result.Revision < minimum {
		return Manifest{}, ErrRollback
	}
	seen := map[string]bool{}
	for _, artifact := range result.Artifacts {
		if artifact.Name == "" || strings.ContainsAny(artifact.Name, "/\\\x00\r\n:") || artifact.Name == "." || artifact.Name == ".." || artifact.Bytes < 0 || artifact.Bytes > 64<<30 || len(artifact.URLs) == 0 || len(artifact.URLs) > 8 {
			return Manifest{}, errors.New("invalid component artifact")
		}
		identity := artifact.Name + ":" + artifact.OS + ":" + artifact.Arch
		if seen[identity] {
			return Manifest{}, errors.New("duplicate component artifact")
		}
		seen[identity] = true
		hash, err := hex.DecodeString(artifact.SHA256)
		if err != nil || len(hash) != 32 || strings.ToLower(artifact.SHA256) != artifact.SHA256 {
			return Manifest{}, errors.New("invalid artifact SHA-256")
		}
		for _, source := range artifact.URLs {
			u, err := url.Parse(source)
			if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
				return Manifest{}, errors.New("artifact source must use HTTPS")
			}
		}
	}
	return result, nil
}
