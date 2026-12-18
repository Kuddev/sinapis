<div align="center">

<img src="assets/sinapis-icon.svg" width="128" height="128" alt="Sinapis" />

# Sinapis · 芥子

**A lightweight, native cross-platform virtual machine launcher built with Go and Mujica UI**

[简体中文](README.md) · **English**

[![Build and validate](https://github.com/Kuddev/sinapis/actions/workflows/build.yml/badge.svg)](https://github.com/Kuddev/sinapis/actions/workflows/build.yml)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/github/license/Kuddev/sinapis?style=flat-square&color=087A60)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-2F6FDB?style=flat-square)](docs/architecture.md)
[![UI](https://img.shields.io/badge/UI-Mujica_Native-087A60?style=flat-square)](https://github.com/Kuddev/mujica-ui)
[![Portable](https://img.shields.io/badge/Portable-%E2%89%A4%2040%20MB-1F9D55?style=flat-square)](docs/validation.md)

[![GitHub Stars](https://img.shields.io/github/stars/Kuddev/sinapis?style=flat-square&logo=github&color=087A60)](https://github.com/Kuddev/sinapis/stargazers)
[![GitHub Forks](https://img.shields.io/github/forks/Kuddev/sinapis?style=flat-square&logo=github)](https://github.com/Kuddev/sinapis/network/members)
[![GitHub Issues](https://img.shields.io/github/issues/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis/issues)
[![Last Commit](https://img.shields.io/github/last-commit/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis/commits/main)
[![Repo Size](https://img.shields.io/github/repo-size/Kuddev/sinapis?style=flat-square)](https://github.com/Kuddev/sinapis)
[![Top Language](https://img.shields.io/github/languages/top/Kuddev/sinapis?style=flat-square&color=00ADD8)](https://github.com/Kuddev/sinapis)
[![Release](https://img.shields.io/github/v/release/Kuddev/sinapis?include_prereleases&style=flat-square&label=Release)](https://github.com/Kuddev/sinapis/releases)

</div>

Sinapis is a native Go + Mujica virtual-machine launcher. Its small package provisions
runtimes and system images on demand. `v0.1.0-preview` targets Windows x64 first,
with Linux and Apple Silicon macOS hosts.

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
disks from 1 to 2048 GiB. Native preparation downloads and resumes both Apple images,
checks their identities, and preserves them when complete preparation components are
missing. Windows preparation from original IPSWs through first boot remains incomplete.
See [the repair and validation record](docs/windows-creation-fixes.md).

## Native Windows startup

Extract the launcher to a writable directory and the native engine to its `engine` subdirectory.
Native iOS devices require FastQVM (`fastqvm.exe`). Upgrade the engine before starting a device with an older QEMU package.
Keep the DLLs and manifests together. Open PowerShell in the launcher directory. This example
registers a prepared 32 GiB device. Adjust the paths and capacity, then replace `VM_ID` with
the returned identifier. Skip `vm create` for an existing registration.

```powershell
.\sinapisctl.exe doctor
.\sinapisctl.exe vm create --engine sinapis-ios --name iPhone16 --directory 'D:\SinapisVMs\iPhone16' --runtime "$PWD\engine" --cpus 4 --memory-gib 4 --disk-gib 32 --cid 3
.\sinapisctl.exe vm list
.\sinapisctl.exe vm start VM_ID
.\sinapisctl.exe vm status VM_ID
.\sinapis.exe
```

Unlock the guest in the device view. Install IPAs once the guest agent is ready.
Use `.\sinapisctl.exe vm stop VM_ID` for a graceful shutdown. Closing the launcher keeps
the VM running. See the [Windows guide](docs/windows-test.md).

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

## FastQVM Engine Benchmarks (vs. QEMU / `qemu-vphone`)

Measured on the same Windows 11 x64 host (AMD Ryzen 9 8940HX, 16 cores / 32 threads) using
`scripts/ios-engine/tests/tcg-compare.py` with identical bare-metal AArch64 (`apple-gxf`) workloads,
64 MiB TB buffer, 8 alternating pairs per test, and verified operation counts and checksums.
Compares current FastQVM (`2ee6f5a`) against `qemu-vphone` (`43f3f0a`, bundled with `vphone-windows v0.5.43`)
and the previous FastQVM baseline (`12280ec`). Values are median execution times in milliseconds (lower is better):

| Workload | `qemu-vphone` (`43f3f0a`) | FastQVM baseline (`12280ec`) | FastQVM current (`2ee6f5a`) | vs. `qemu-vphone` | Pair wins |
| --- | ---: | ---: | ---: | ---: | ---: |
| Cold translation (`cold`) | 97.878 | 67.852 | **59.813** (58.547 vs. baseline) | **-38.89%** | 8/8 |
| Indirect branch (`branch`) | 72.385 | 56.326 | **56.237** | **-22.31%** | 8/8 |
| Direct jump (`direct`, default) | 2.197 | 5.932 | **2.127** | **-3.23%** | 8/8 |
| Switch dispatch (`switches`) | 133.162 | 90.442 | **91.756** | **-31.09%** | 8/8 |
| 2-CPU direct remap (`direct-remap`) | 126.340 | 44.063 | **45.225** | **-64.20%** | 8/8 |
| 2-CPU return remap (`return-remap`) | 175.966 | 133.407 | **132.642** | **-24.62%** | 8/8 |

- On the same host running iOS 26.6.2 (3 GiB RAM, 4 vCPUs), cold boot to `health_ok` measured `151.62 s`, `144.20 s`, and `134.98 s` across three runs (down from `185.10 s` previously). With the separated `tb_arena` (192 B compact TB), a `1536 MiB` code buffer holds ~3.01–3.04M translated blocks with zero full flushes prior to readiness, and decommits ~551–584 MiB back to Windows on flush.
- The launcher enables `SINAPIS_TCG_LONG_TB=3` and `SINAPIS_TCG_TB_ARENA=1` by default (both overridable with `=0`), clamps default vCPUs to physical / P-core counts, and uses tiered P-core pinning on hybrid CPUs with limited P-cores.
- Microbenchmarks measure CPU translation and branch execution only; end-to-end frame rate remains subject to host GPU drivers, memory headroom, and guest background activity.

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
Actions builds on three native hosts. Use the Release's actual attachments
for download URLs, architectures and checksums.

Mujica is vendored at `sinapis-polish` commit `a9b3347`. Lyt/Pura compatibility
checks and measured results are in [validation](docs/validation.md). The warmed
1000-device library paints in about 0.50ms with zero heap allocations on the Linux
arm64 development host; native startup, memory and GPU measurements are separate.

[Architecture](docs/architecture.md) · [UI implementation](docs/ui-spec.md) ·
[Mujica integration](docs/mujica-ui.md) · [AI contract draft](docs/ai-api.md) ·
[Upstream versions](docs/upstream.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)

Sinapis is Apache-2.0 licensed. Runtime components retain their own licenses.
Packages contain no guest OS images.
