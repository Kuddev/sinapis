package signed

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func signed(t *testing.T, key ed25519.PrivateKey, value any) Envelope {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return Envelope{KeyID: keyIDPrivate(key), Payload: data, Signature: ed25519.Sign(key, data)}
}
func keyIDPrivate(key ed25519.PrivateKey) string { return KeyID(key.Public().(ed25519.PublicKey)) }
func TestOfflineRootReleaseRotationAndManifestIntegrity(t *testing.T) {
	now := time.Unix(1000, 0)
	rootPub, root, _ := ed25519.GenerateKey(rand.Reader)
	releasePub, release, _ := ed25519.GenerateKey(rand.Reader)
	keyset := Keyset{SchemaVersion: 1, Revision: 4, Expires: 2000, Keys: []Key{{ID: KeyID(releasePub), Public: releasePub, Components: []string{"recipe"}, Channels: []string{"preview"}, NotBefore: 900, Expires: 1900}}}
	keys, err := VerifyKeyset(rootPub, signed(t, root, keyset), 3, now)
	if err != nil {
		t.Fatal(err)
	}
	manifest := Manifest{SchemaVersion: 1, Revision: 9, Component: "recipe", Channel: "preview", Version: "1.2.0", Expires: 1800, Artifacts: []Artifact{{Name: "index.json", OS: "any", Arch: "any", SHA256: strings.Repeat("a", 64), Bytes: 128, URLs: []string{"https://example.com/recipes/v1/index.json"}}}}
	envelope := signed(t, release, manifest)
	if _, err = VerifyManifest(keys, envelope, "recipe", "preview", 9, now); err != nil {
		t.Fatal(err)
	}
	envelope.Payload[10] ^= 1
	if _, err = VerifyManifest(keys, envelope, "recipe", "preview", 0, now); err == nil {
		t.Fatal("tampered payload accepted")
	}
	envelope = signed(t, release, manifest)
	if _, err = VerifyManifest(keys, envelope, "recipe", "stable", 0, now); err == nil {
		t.Fatal("cross-channel key accepted")
	}
	if _, err = VerifyManifest(keys, envelope, "engine", "preview", 0, now); err == nil {
		t.Fatal("cross-component key accepted")
	}
	if _, err = VerifyManifest(keys, envelope, "recipe", "preview", 10, now); !errors.Is(err, ErrRollback) {
		t.Fatal(err)
	}
	if _, err = VerifyKeyset(rootPub, signed(t, root, keyset), 5, now); !errors.Is(err, ErrRollback) {
		t.Fatal(err)
	}
	if _, err = VerifyManifest(keys, envelope, "recipe", "preview", 0, time.Unix(1900, 0)); err == nil {
		t.Fatal("expired key accepted")
	}
	keyset.Revision++
	keyset.Keys = nil
	rotated, err := VerifyKeyset(rootPub, signed(t, root, keyset), 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyManifest(rotated, envelope, "recipe", "preview", 0, now); err == nil {
		t.Fatal("revoked release key accepted")
	}
}
