<div align="center">

<img src="assets/sinapis-icon.svg" width="128" height="128" alt="Sinapis" />

# Sinapis

**A lightweight, native cross-platform virtual machine launcher built with Go and Mujica UI**

Portable package <= 40 MB · Powered by [FastQVM](https://github.com/Kuddev/fastqvm) · Windows x64, Linux, and macOS Apple Silicon

<p>
  <a href="https://sinapis.ketty.ccwu.cc"><img src="https://img.shields.io/badge/Website-sinapis.ketty.ccwu.cc-087A60?style=flat-square" alt="Website" /></a>
  <a href="https://github.com/Kuddev/sinapis/actions/workflows/build.yml"><img src="https://github.com/Kuddev/sinapis/actions/workflows/build.yml/badge.svg" alt="Build and validate" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+" /></a>
  <a href="docs/architecture.md"><img src="https://img.shields.io/badge/Platform-Windows%20%7C%20Linux%20%7C%20macOS-2F6FDB?style=flat-square" alt="Platform" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/Kuddev/sinapis?style=flat-square&color=087A60" alt="License" /></a>
</p>

<p>
  <a href="https://github.com/Kuddev/sinapis/stargazers"><img src="https://img.shields.io/github/stars/Kuddev/sinapis?style=flat-square&logo=github&color=087A60" alt="GitHub Stars" /></a>
  <a href="https://github.com/Kuddev/sinapis/releases"><img src="https://img.shields.io/github/v/release/Kuddev/sinapis?include_prereleases&style=flat-square&label=Release" alt="Release" /></a>
  <a href="https://linux.do"><img src="https://img.shields.io/badge/%E5%8F%8B%E9%93%BE-linux.do-ffb003?style=flat-square&logo=discourse&logoColor=white" alt="linux.do" /></a>
</p>

**English** · [简体中文](README.zh-CN.md)

</div>

---

Sinapis (芥子, "a universe inside a mustard seed") is a native Go + [Mujica UI](https://github.com/Kuddev/mujica-ui) virtual machine launcher designed to keep the desktop package compact while provisioning runtimes and system images on demand. `v0.1.2-preview` focuses on native Windows x64 first, alongside Linux x64 and macOS Apple Silicon hosts.

Paired with [FastQVM](https://github.com/Kuddev/fastqvm), Sinapis manages prepared iOS VMs, supports session wake/unlock and multi-touch gesture input, drives repeatable IPA build-install-launch loops via `vphoned`, isolates test baselines with `qcow2` snapshots, and exposes a stdio MCP server for semantic UI automation.

- **Official Website:** [sinapis.ketty.ccwu.cc](https://sinapis.ketty.ccwu.cc)
- **Windows Setup & Acceptance:** [docs/windows-test.md](docs/windows-test.md)
- **Windows IPA Dev Loop:** [docs/windows-ios-devloop.md](docs/windows-ios-devloop.md)

<p align="center">
  <img src="docs/screenshots/v2/library-dark-1280x800.png" alt="Sinapis dark device library" width="1040" />
</p>

<p align="center">
  <img src="docs/screenshots/v2/detail-apps-dark-1280x800.png" alt="Sinapis IPA app manager" width="1040" />
</p>

These native Mujica screenshots are rendered offscreen using UI fixture data for devices and task progress.

## Key Capabilities

- **Native Mujica Desktop & Unified CLI:** Device library, guided creation wizard, task timeline, device viewport, runtime manager, environment checks, and settings. Includes mustard-jade light/dark themes, Classic presets, system appearance sync, Chinese/English localization, reduced motion, and full keyboard navigation.
- **Virtualized Performance:** 1,000-device library paints in ~0.50 ms with zero heap allocations on the warmed Linux arm64 reference host, alongside bounded command search, log drawer, cancellable tasks, and diagnostic export.
- **Persistent Background Daemon:** Closing the desktop window keeps running VMs alive. Handles VM registration, graceful shutdown, run-guard locks against dual-write corruption, host-to-guest timezone sync, and separate wake-screen vs. unlock receipts on resume.
- **Interactive Device Input & Audio:** 120 Hz device input queue with two-finger scroll continuation, wheel merging, and target switching; VirtIO audio support over DirectSound with underrun/buffer-loss recovery when paired with the signed guest HAL.
- **IPA Development Loop:** XML/binary plist inspection, streaming upload, installation, launch, crash log retrieval, and separate receipts for installation status, process PID, and RunningBoard foreground verification.
- **Baseline Snapshots & AI Automation (MCP):** External `qcow2` baseline snapshots with SHA-256 verification and a native stdio MCP JSON-RPC 2.0 server (`sinapis mcp`) over `virtio-vsock` offering semantic UI tree tools (`ios_ui_snapshot`, `ios_ui_query`, `ios_ui_click`, `ios_ui_fill`, `ios_ui_wait_for`, `ios_ui_assert`, `ios_ui_diff`).
- **Verifiable Runtime Cache:** Pinned TOML runtime recipes, SHA-256 content cache, resumable range downloads, single-file mirror overrides, HTTP(S)/SOCKS5 proxies, and cache cleanup.

> **Current Preview Scope:** The creation wizard reads supported device/firmware pairings offline and accepts sparse disks from 1 to 2048 GiB. Native preparation downloads, resumes, and verifies both Apple firmware images while preserving files when complete preparation components are missing. Full Windows end-to-end recovery from raw IPSWs through first boot remains in progress; see [docs/windows-creation-fixes.md](docs/windows-creation-fixes.md) and [docs/handoff-20261206-native-ios.md](docs/handoff-20261206-native-ios.md).

## FastQVM Engine Benchmarks (vs. QEMU / `qemu-vphone`)

Measured on the same Windows 11 x64 host (AMD Ryzen 9 8940HX, 16 cores / 32 threads) using `scripts/ios-engine/tests/tcg-compare.py` with identical bare-metal AArch64 (`apple-gxf`) workloads, 64 MiB TB buffer, 8 alternating pairs per test, and verified operation counts and checksums. Compares current [FastQVM](https://github.com/Kuddev/fastqvm) (`2ee6f5a`) against `qemu-vphone` (`43f3f0a`, bundled with `vphone-windows v0.5.43`) and the previous FastQVM baseline (`12280ec`). Values are median execution times in milliseconds (lower is better):

| Workload | `qemu-vphone` (`43f3f0a`) | FastQVM baseline (`12280ec`) | FastQVM current (`2ee6f5a`) | vs. `qemu-vphone` | Pair wins |
| --- | ---: | ---: | ---: | ---: | ---: |
| Cold translation (`cold`) | 97.878 | 67.852 | **59.813** (58.547 vs. baseline) | **-38.89%** | 8/8 |
| Indirect branch (`branch`) | 72.385 | 56.326 | **56.237** | **-22.31%** | 8/8 |
| Direct jump (`direct`, default) | 2.197 | 5.932 | **2.127** | **-3.23%** | 8/8 |
| Switch dispatch (`switches`) | 133.162 | 90.442 | **91.756** | **-31.09%** | 8/8 |
| 2-CPU direct remap (`direct-remap`) | 126.340 | 44.063 | **45.225** | **-64.20%** | 8/8 |
| 2-CPU return remap (`return-remap`) | 175.966 | 133.407 | **132.642** | **-24.62%** | 8/8 |

- **iOS 26.6.2 Cold Boot & Memory Decommit:** On the same host (3 GiB RAM, 4 vCPUs), cold boot to `health_ok` measured `151.62 s`, `144.20 s`, and `134.98 s` across three runs (down from `185.10 s` previously). With the separated `tb_arena` (192 B compact TB, 40% smaller than upstream's 320 B 5-exit layout), a `1536 MiB` pure code buffer holds ~3.01–3.04M translated blocks with zero full flushes prior to readiness and decommits ~551–584 MiB back to Windows on flush (111–120 ms).
- **Default Launcher Policy:** Sinapis enables `SINAPIS_TCG_LONG_TB=3` and `SINAPIS_TCG_TB_ARENA=1` by default (both overridable with `=0`), clamps default vCPUs to physical / P-core counts, and uses `tiered` P-core thread pinning on hybrid CPUs with limited P-cores.
- **Measurement Boundary:** Bare-metal microbenchmarks measure CPU translation and branch execution only; end-to-end frame rate remains subject to host GPU drivers, memory headroom, and guest background activity.

## Quickstart

### Windows Native

Extract the Sinapis launcher to a writable directory and place the native FastQVM engine (`fastqvm.exe` with its DLLs and manifest) inside the `engine` subdirectory. Older QEMU bundles must be updated to FastQVM before starting a native iOS device. Open PowerShell in the launcher directory, adjust paths and capacity as needed, and replace `VM_ID` with the identifier returned by `vm create` (skip `vm create` for an already registered device):

```powershell
.\sinapisctl.exe doctor
.\sinapisctl.exe vm create --engine sinapis-ios --name iPhone16 --directory 'D:\SinapisVMs\iPhone16' --runtime "$PWD\engine" --cpus 4 --memory-gib 4 --disk-gib 32 --cid 3
.\sinapisctl.exe vm list
.\sinapisctl.exe vm start VM_ID
.\sinapisctl.exe vm status VM_ID
.\sinapis.exe
```

Unlock the guest in the device viewport, install IPAs once the guest agent is ready, and use `.\sinapisctl.exe vm stop VM_ID` for a graceful shutdown. Closing the desktop window leaves running VMs active in the background. See [docs/windows-test.md](docs/windows-test.md) and [docs/windows-ios-devloop.md](docs/windows-ios-devloop.md).

### Linux / WSL CLI

Register and control an existing `vphone-linux` bundle:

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

Put flags before positional arguments. Structured results go to stdout, stage progress and errors go to stderr, and failed or cancelled commands exit nonzero. When installation succeeds before launch fails, the result retains `installed: true`.

On macOS, prepare research mode and a bundle with [vphone-cli](https://github.com/Lakr233/vphone-cli), then register it using `--engine vphone-cli --runtime /absolute/path/to/vphone-cli`. Guest HTTP forwarding must be explicitly configured on loopback upstream.

### Downloads and Cache

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove SHA256
```

Rerun an interrupted download to resume automatically. Use `--cache DIR` to select a cache directory and `--mirror URL` to supply an alternate download URL for a single-file recipe while keeping its pinned SHA-256 check. Standard proxy environment variables apply when `--proxy` is omitted.

## Build from Source

Requires Go 1.26+ and Python 3 (for packaging). Linux native UI builds require X11/XCB, Vulkan, and Pango/Cairo development headers; macOS GUI builds require CGO and the Apple SDK on macOS.

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

- Portable archives include `BUILD.json` and SHA-256 manifests; packaging fails if an archive exceeds 40 MB.
- Development preview packages are unsigned and macOS `.app` bundles are not notarized. Check actual GitHub Release attachments for download URLs, architectures, and SHA-256 checksums.
- Mujica UI is vendored at `sinapis-polish` commit `a9b3347`, requiring no private tokens to build.

## Documentation and Licenses

- [Architecture](docs/architecture.md) · [UI Specification](docs/ui-spec.md) · [Mujica Integration](docs/mujica-ui.md)
- [AI API Contract Draft](docs/ai-api.md) · [Validation Record](docs/validation.md) · [Upstream Versions](docs/upstream.md) · [Third-Party Notices](THIRD_PARTY_NOTICES.md)

Sinapis source code is licensed under [Apache-2.0](LICENSE). Runtime components and [FastQVM](https://github.com/Kuddev/fastqvm) retain their respective upstream licenses. Sinapis packages contain no guest OS images.
