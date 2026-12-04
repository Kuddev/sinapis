# Sinapis / 芥子

Independent project: `github.com/Kuddev/sinapis`. Do not edit Lyt, Pura or the
shared Mujica checkout to implement application-specific behavior.

- Read `docs/architecture.md` and `docs/ui-spec.md` before changing UI boundaries.
- Use Go and native Mujica controls. Keep guest OSes and runtime binaries out of Git.
- UI state belongs to the window thread. Background work publishes bounded events
  and wakes the window only when something changes; never poll to animate an idle UI.
- Keep filesystem, process and network operations outside view declarations.
- Put the Sinapis theme in this repository. Classic delegates to the unchanged
  upstream themes. Respect reduced motion and expose meaningful control labels.
- Runtime capabilities must describe implemented, verified operations. Never display
  a running VM, installed app, successful download or available snapshot speculatively.
- Integrate complete iOS VMs through upstream backends. Do not start a replacement
  iOS framework or promise native arm64 execution on an x86 host.
- Test protocol failures, cancellation and malformed IPA files. Mark simulated guest
  tests separately from tests performed with a real VM.
- Keep the GitHub repository private until the user explicitly changes that decision.
