# F11: signed component metadata

`internal/signed` verifies an Ed25519 offline-root-signed release keyset, followed
by an exact-byte signed component manifest. Keys have IDs derived from their
public keys, validity windows, component scopes and stable/preview channel scopes.
Rotation replaces the root-authorized keyset; removed release keys stop being
accepted. Application, engine, recipe, guest-agent, firmware and plugin manifests
share this envelope but have independent component identities and revisions.

Verification checks signatures before decoding payloads, rejects unknown fields,
expired keys/manifests, channel substitution, oversized metadata and revisions
below the caller's persisted floor. Artifact sizes, canonical SHA-256 values and
HTTPS sources are validated before any download. A downloaded object must still
pass the CAS hash check; signing metadata does not bypass content verification.

Production root keys and update endpoints have not been configured. Remote OTA
therefore remains unavailable; built-in pinned recipes remain usable. A/B
activation, persistent revision floors and rollback UI must be connected before
an update can be installed. No private signing key is stored in this repository.

Tests use ephemeral keys and cover tampering, scope/channel isolation, expiry,
rollback rejection and release-key revocation.
