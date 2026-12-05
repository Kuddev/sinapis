# F1: sinapis.v1 control API

The desktop and VM, guest, runtime-download, cache, doctor and inspection CLI
commands call protobuf/gRPC services in `api/sinapis/v1/control.proto`.
`internal/hostapp` assembles the daemon backend; `internal/app` imports neither
engines nor storage. `--json` returns the protobuf JSON representation of Update.
The OS-protected IPC endpoint is `run/sinapis.sock` (0600 in a 0700 directory),
or `\\.\pipe\sinapis-<SID>-<root-hash>` with a current-user-only DACL on Windows.
The Windows suffix is the first 128 bits of SHA-256 of the lowercase absolute
data directory. Each directory has its own endpoint so independent daemons and
clients cannot connect to another directory's library.

LocalSession authenticates possession of the OS user's local IPC access, then
issues a 24-hour token. The transport rejects TCP, including loopback TCP.
Tokens remain in memory; only their hashes are retained by the daemon.
The trusted local desktop/CLI receives admin. An admin can delegate a token;
its default scopes are read and operate. Install, files, shell, ai and admin
are separate scopes. Service/action routing is checked before dispatch, so an
operation cannot evade its scope by being submitted to another service.
Revocation takes effect on subsequent calls. Remote access is disabled.

Every mutation records accepted and completed/failed/cancelled audit entries.
The append-only JSONL chain contains the previous line's SHA-256 and rotates at
50,000,000 bytes. A process lock permits only one writer. Errors do not echo
credentials or command payloads into audit metadata. An audit write failure
prevents a new mutation from starting. Partial outcomes remain in the final
Update: an installed IPA with a failed launch retains installed=true.

Event subscription is separate from operation observation. The desktop uses a
bounded mailbox for subscription updates and leaves active-operation state and
unsaved settings drafts intact. The client reconnects from its sequence cursor;
a cursor gap reloads the snapshot. It performs no periodic idle refresh.
Closing an operation stream cancels its current request; VM engine lifetime
belongs to the daemon and persists independently of desktop windows.

The old HTTP implementation remains an internal compatibility component for
existing transport tests. The executable's daemon entry point serves gRPC.
Pool APIs are declared and return Unimplemented until CoW leasing is available.
Idempotency keys are rejected before execution until their replay state machine
is implemented. Forced VM start bypasses only F10 memory admission.

Validation: real local-socket authentication, scope isolation, service routing,
revocation, cancellation, partial-success serialization and cursor expiry tests;
CLI inspection through a real daemon; executable CLI/IPC smoke. Synthetic guest
fixtures remain distinct from real iOS validation.
