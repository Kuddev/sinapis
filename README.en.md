# Sinapis

[简体中文](README.md)

Sinapis is a native Go + Mujica virtual-machine launcher. Its small package provisions
runtimes and system images on demand. `v0.1.0-preview` targets Windows x64 first,
with Linux and Apple Silicon macOS hosts. The repository and preview remain private.

The current build manages existing complete iOS VMs, downloads verified runtime
files, and installs/launches IPAs through vphoned. Start with the
[Windows setup and acceptance guide](docs/windows-test.md).

![Light device library](docs/screenshots/library-light-1280x800.png)
![Dark device details](docs/screenshots/detail-dark-1280x800.png)

These native Mujica screenshots use UI fixtures for devices and task progress.

## Features

- Device library, four-step creation UI, task timeline, device details, runtimes,
  environment checks and settings.
- Specified green light/dark themes, Classic presets, system appearance, Chinese
  and English, reduced motion and keyboard navigation.
- Virtualized device lists, bounded command search, log drawer, cancellation and
  diagnostic export.
- Existing iOS VM registration, engine launch, graceful shutdown and logs. An
  independent daemon keeps the VM running after the UI closes.
- XML/binary IPA metadata checks, streaming upload, installation and launch, with
  distinct results for installation, process startup and verified foreground state.
- Pinned TOML runtime recipes, SHA-256 caching, resumable downloads, mirrors,
  HTTP(S)/SOCKS5 proxies and cache cleanup.

The creation UI reads supported device/firmware pairings offline and accepts sparse
disks from 64 to 2048 GiB. Native preparation downloads and resumes both Apple images,
checks their identities, and preserves them when complete preparation components are
missing. Windows preparation from original IPSWs through first boot remains incomplete.
See [the repair and validation record](docs/windows-creation-fixes.md). macOS Reims/VZ lifecycle,
full VM saved state, embedded display and MCP are also pending. Existing VM/IPA
paths have protocol and process-test coverage; real iOS execution still needs
validation on a supported host.

## Windows

The portable archive contains `sinapis.exe` and `wsl/sinapis`. Windows uses native
Win32/Direct3D/DirectWrite; vphone-linux runs inside WSL2.

1. Follow the upstream [WSL instructions](https://github.com/YahiaAngelo/vphone-linux/blob/main/docs/WSL.md)
   to prepare the runtime and a complete iOS VM.
2. Copy `wsl/sinapis` into the WSL filesystem, make it executable, and set that
   Linux path as the WSL helper in Settings.
3. Choose “Connect existing device” in the library. VM and runtime directories
   must be WSL Linux paths. Register, refresh the library and start the device.
4. Once vphoned is ready, keep this command running inside WSL:

```sh
sinapis ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

Set the Windows guest endpoint to `http://127.0.0.1:1339`. With WSL localhost
forwarding available, choose a Windows IPA file in device details, inspect it and
install it. The [setup guide](docs/windows-test.md) includes troubleshooting.

## Linux / WSL CLI

Register an existing vphone-linux bundle:

```sh
sinapis doctor
sinapis vm create --name myphone --directory /absolute/path/to/vm --runtime /absolute/path/to/vphone-linux --cid 3 --endpoint vsock://3:1339
sinapis vm list
sinapis vm start VM_ID
sinapis ios health --endpoint vsock://3:1339
sinapis ipa inspect ./Example.ipa
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis ios launch --endpoint vsock://3:1339 dev.example.app
sinapis vm log VM_ID
sinapis vm stop VM_ID
```

Replace `VM_ID` with the returned identifier. Put flags before positional arguments.
Results go to stdout, progress/errors to stderr, and failed or cancelled commands
return nonzero. An installation that succeeds before launch fails retains
`installed: true` in its result.

On macOS, prepare research mode and a bundle using [vphone-cli](https://github.com/Lakr233/vphone-cli),
then register it with `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`.
The guest HTTP endpoint requires an explicit loopback forward configured upstream.

## Downloads and cache

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove SHA256
```

Repeat an interrupted download to resume. `--cache DIR` chooses the cache;
`--mirror URL` adds a source for a single-file recipe while retaining its hash.
Standard proxy environment variables apply when `--proxy` is omitted. A verified
file enters the cache; extraction and guest provisioning are separate steps.

## Build

Go 1.26+ and Python 3 are required. Linux UI dependencies are X11/XCB, Vulkan and
Pango/Cairo. macOS GUI builds require CGO and the Apple SDK on a Mac.

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

Archives include `BUILD.json` and SHA-256 files. Packaging rejects archives above
40MB. Development packages are unsigned; the macOS app is not notarized. GitHub
Actions builds on three native hosts. Use the private Release's actual attachments
for download URLs, architectures and checksums.

Mujica is vendored at `sinapis-polish` commit `412bbbb`. Lyt/Pura compatibility
checks and measured results are in [validation](docs/validation.md). The warmed
1000-device library paints in about 0.50ms with zero heap allocations on the Linux
arm64 development host; native startup, memory and GPU measurements are separate.

[Architecture](docs/architecture.md) · [UI implementation](docs/ui-spec.md) ·
[Mujica integration](docs/mujica-ui.md) · [AI contract draft](docs/ai-api.md) ·
[Upstream versions](docs/upstream.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)

Sinapis is Apache-2.0 licensed. Runtime components retain their own licenses.
Packages contain no guest OS images.
