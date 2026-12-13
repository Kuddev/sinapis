# F4: content-addressed objects and VM references

Objects use `store/sha256/<first-two>/<full-sha256>` beneath the selected data
root. Incomplete downloads use `.part` and retain validated Range checkpoints.
Legacy objects whose filenames omitted the prefix migrate under both old and new
object locks. Existing objects are rehashed before reuse.

`refs/<UUIDv7>.json` records a versioned, deduplicated list of immutable objects.
References can be registered before a download completes. Removing or collecting
an object holds the reference lock and rechecks all owners before taking its
object lock. Active downloads and referenced objects are retained; malformed
reference metadata stops collection. Partial downloads are excluded from GC.
Removing a VM releases its references before a subsequent explicit GC.

Offline import streams a regular file into a temporary object, verifies its
expected SHA-256, syncs it and publishes it under the canonical content name.
A mismatched import never becomes a shared object. References and VM disk
metadata describe immutable bases; qcow2 overlay creation is an engine operation
and is not inferred from metadata alone.

Validation covers migration/reverification, matching and mismatching imports,
shared reference protection, release/GC and refusal to collect with corrupt
reference metadata, in addition to the existing resumable-transfer suite.
