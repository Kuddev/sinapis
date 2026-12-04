# F3: versioned VM packages

VM metadata lives in `vms/<UUIDv7>/vm.toml` with `schema_version = 1`.
Names are metadata; rename preserves the UUID and disk paths. Resources record
RAM in MiB, display refresh defaults remain an engine setting, and overlays name
canonical SHA-256 backing objects. Snapshot and application manifests carry the
same schema version. Package-relative paths reject traversal and absolute paths.

New packages are assembled in a staging directory, synced and renamed. Metadata
updates first preserve the previous document, then sync and atomically replace
the new document. Windows uses `MoveFileEx` with write-through. A package `.lock`
is held while its engine runs and during metadata changes. The external-bundle
ownership lock also remains in place to interoperate with existing engines.

Legacy `machines/<32-hex-id>/vm.json` records migrate to UUIDv7 packages on read.
The original JSON and external disk bundle stay in place. A source hash and UUID
are stored in both the package and migration marker; interruption between those
writes resumes using the published UUID. Changed legacy metadata is rejected.
An active legacy engine prevents migration until its disk lock is released.
Unsupported future versions are reported without rewriting the document.

Validation covers package layout, rename/backup recovery, future-version refusal,
active-package locking, interrupted legacy migration, changed-source rejection,
snapshot graph/path validation and UUID ordering. Lifecycle tests use synthetic
external QMP processes.
