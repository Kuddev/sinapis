# F2: ordered daemon events

Events carry seq, time, vm_id, task_id, type and payload. The daemon keeps 65,536
entries in a ring. Subscription cursors are exclusive; slow readers receive
OutOfRange when their history expires. Filters never block publishers, and each
consumer receives its own payload bytes.

Task and audit events are appended and synced before publication. The journal
also records sequence reservations in blocks of 65,536 before those numbers can
be used, so a restart cannot reuse numbers previously issued to volatile events.
A restart can therefore leave sequence holes. A general subscription reports
such a hole explicitly and reloads a snapshot. A subscription restricted to
durable task/audit event types can replay its preserved events across the hole.
The journal has one process-level writer; a write failure stops publication.

The API maps cursor expiry to gRPC OutOfRange. Snapshot includes the cursor taken
before loading state; a subscriber catches concurrent changes after that cursor.
Engine start, pause/resume and process exit publish engine.state. Active tasks
publish task.progress, and confirmed mutation snapshots publish vm.state.
