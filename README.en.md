# Sinapis

Sinapis is a standalone native Go + Mujica launcher for complete virtual machines.
The repository is private. This development preview integrates existing iOS VMs;
it does not ship Apple firmware, operating systems or preinstalled VM images.

Current features:

- Native device library, IPA installer, runtimes, environment and settings pages.
- The specified green light/dark themes, unchanged Classic themes and reduced motion.
- XML and binary IPA metadata inspection; streaming vphoned upload, installation and optional launch.
- A single `sinapis` program for GUI, CLI and an independent daemon. The Windows
  archive also includes a Linux CLI helper under `wsl/sinapis`.
- Local Unix sockets on Linux/macOS, user-restricted named pipes on Windows.
- Existing VM registration, external engine launch, graceful shutdown, bounded log reads,
  persistent VM definitions and process-scoped ownership locks.
- A Windows UI adapter that calls the WSL CLI directly with argument arrays.
- TOML runtime recipes with pinned versions, sizes and SHA-256 hashes, resumable
  content-addressed downloads, mirrors, HTTP(S)/SOCKS proxies and per-entry cache removal.

Build with Go 1.26+ and Python 3:

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
python3 scripts/build.py
```

Linux UI dependencies are X11/XCB, Vulkan and Pango/Cairo. macOS GUI builds need
CGO and the Apple SDK on a Mac. Windows uses native Win32/Direct3D/DirectWrite.
Vendored source dependencies allow CI to build without a private Mujica token.

For an already provisioned vphone-linux VM on Linux or inside WSL:

```sh
sinapis vm create --name myphone --directory /absolute/vm --runtime /absolute/vphone-linux --cid 3
sinapis vm list
sinapis vm start VM_ID
sinapis vm log VM_ID
sinapis ios health --endpoint vsock://3:1339
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis vm stop VM_ID
```

`vm create` currently registers an existing bundle. It does not create guest firmware.
Closing the UI does not stop the daemon or its engine. A process being created does
not establish that iOS is ready. Sinapis never substitutes a global process kill for
a confirmed shutdown. Ownership locks protect against concurrent Sinapis starts,
not external programs bypassing the launcher.

For Windows IPA uploads, start the VM in WSL, then run `sinapis ios bridge` there.
With WSL localhost forwarding enabled, connect the desktop to `http://127.0.0.1:1339`.
For library operations, configure the WSL distribution/helper in the runtimes page;
VM and runtime paths refer to the Linux filesystem.

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove SHA256
```

Without `--proxy`, standard proxy environment variables apply. A download is only
published after its SHA-256 matches. Downloading a runtime does not install it.

Known limits: automated firmware provisioning, the full creation wizard, macOS
Reims/VZ lifecycle integration, saved guest memory, embedded console, MCP and CPU
translation are not implemented. Existing VM and IPA paths still need real guest
validation. macOS builds are not signed/notarized. See [validation](docs/validation.md)
for the distinction between synthetic protocol tests, CI and physical host tests.
