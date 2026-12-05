# Sinapis / 芥子

Independent project: `github.com/Kuddev/sinapis`. Independent cross-platform launcher repository.

- Read `docs/architecture.md` and `docs/ui-spec.md` before changing UI boundaries.
  `docs/spec/08-core-plan.md` sets core delivery and release gates, with its opening
  user decision retaining native Windows/Linux and performance requirements.
  `docs/spec/07-ui-v3.md` is the current UI and release specification; it supersedes
  conflicting values in `03-ui-v2.md`, which supersedes `02-ui.md`. `04-plan-v2.md` defines delivery order and
  `05-send-to-astra-v2.md` preserves the combined handoff. Implement the specified
  design; all visual tokens belong in `internal/design/tokens.go`.
- `docs/spec/06-foundations.md` fixes the P0 foundation formats and interfaces.
  Freeze `sinapis.v1` gRPC, cursor events, UUIDv7 VM packages, shared frame/input
  and `sinapis.agent.v1` contracts before adding client-specific paths.
- Use Go and native Mujica controls. Keep guest OS images and runtime binaries
  out of Git. Keep credentials, real settings and guest data outside the repository.
- Prioritize native Windows iOS creation and app execution. WSL is an explicit
  legacy adapter, not the default route or a substitute for native support.
- Keep UI, daemon, CLI, provisioning and host APIs in Go. CPU translation belongs
  in Rust; reuse QEMU C device models and Rust GPU components behind a separate
  engine process. Do not cgo-link the engine into Go or allocate guest RAM on the
  Go heap. IPC carries control; frame transport uses shared memory.
- Daily launcher builds reuse a pinned engine artifact. Build the engine only
  when its source or build inputs change, in its own workflow. Preserve upstream
  licenses, attribution and source provenance for integrated upstream engines.
- `internal/app` owns the window model and views. UI state is written on the
  window thread. Workers publish immutable snapshots through the bounded mailbox;
  progress coalesces, final results are retained, and idle UI never polls.
- Views perform no filesystem, network or process operations. Use `internal/uiapi`
  requests; `service` and `runtimeui` own I/O, and the daemon owns VM lifetime.
- Shared Mujica changes are authorized on the isolated `sinapis-polish` branch.
  Pin the reviewed commit, record it in `third_party/mujica/source.json`, and vendor
  its source. Preserve Classic presets and keep Sinapis-specific UI changes scoped cleanly.
- Respect reduced motion, meaningful control names, keyboard focus and the
  performance contracts in `docs/mujica-ui.md`.
- Runtime capabilities describe implemented operations. State follows actual
  responses: distinguish an accepted start, guest readiness, installed IPA,
  started process and verified foreground application.
- Integrate full iOS VMs through upstream backends. The x86 host uses ARM emulation;
  WHP/KVM availability alone does not establish cross-architecture acceleration.
- Test malformed IPA files, protocol failures, cancellation and partial success.
  Keep synthetic guest tests and real VM results separately identifiable.
- Review each independent change, run its relevant checks, stage only its files
  and commit. Record failed checks accurately. Push and release only within the
  user's explicit authorization; release success requires a verified artifact.
- When recovering a conversation, check existing relay state first
  (`docs/codex-relay.md`). A source thread at its reply limit may already have a
  live successor. Keep that successor running and inspect its progress with
  `status`/`follow`; do not stop it simply to move work into the visible conversation.
