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

[Features](#-features) · [Screenshots](#-screenshots) · [Platforms](#-platform-matrix) · [Build](#-build) · [Usage](#-usage) · [Upstream & License](#-upstream-projects--license)

</div>

---

**Sinapis** is a standalone native Go + [Mujica UI](https://github.com/Kuddev/mujica-ui) launcher for complete virtual machines. It ships without WebView overhead and never redistributes Apple firmware, operating systems, ROMs, or preinstalled VM images.

This **v0.1 development preview** focuses on the native desktop shell, independent daemon & IPC lifecycle management, resumable runtime downloads, and end-to-end IPA inspection, streaming upload, installation, and launch against already provisioned iOS VMs.

## ✨ Features

- **Native Desktop UI (No WebView)**: Device library, IPA installer, runtimes, host doctor, and settings pages with Sinapis green light/dark themes, Classic themes, and reduced-motion support.
- **Single Binary, Three Roles**: One `sinapis` executable serves the native GUI, independent background daemon, and CLI. The Windows portable archive also includes a Linux CLI helper at `wsl/sinapis`.
- **Safe Process Isolation & Local IPC**: User-restricted Windows named pipes and Linux/macOS Unix domain sockets, paired with inheritable process-scoped ownership locks to prevent concurrent starts on the same VM disk.
- **Read-Only IPA Inspection & Streaming Install**: Parses XML and binary `Info.plist` metadata without extracting archives to host storage; streams uploads to `vphoned`, installs apps, and optionally launches them while distinguishing partial success.
- **Windows → WSL2 Bridge**: Native Windows UI invokes the WSL CLI helper directly with argument arrays and uploads Windows-hosted IPAs over loopback HTTP (`sinapis ios bridge`).
- **Verified Runtime Cache**: Pinned TOML download recipes with exact byte sizes and SHA-256 verification, HTTP `Range` / `If-Range` resume, mirror fallback, `HTTP(S)` / `SOCKS5` proxy support, and locked per-entry cache cleanup.

## 🖼 Screenshots

Real offscreen-rendered launcher frames captured on Linux arm64 (no simulated iOS screens):

| Light Theme · Devices | Dark Theme · Applications |
| :---: | :---: |
| ![Devices Light](docs/screenshots/1280x800-devices-light.png) | ![Apps Dark](docs/screenshots/1280x800-apps-dark.png) |

## 💻 Platform Matrix

| Host OS | Native UI Backend | Local IPC | Current VM Integration |
| :--- | :--- | :--- | :--- |
| **Windows** (`amd64`) | Win32 / Direct3D / DirectWrite | Named Pipe | Windows GUI + bundled `wsl/sinapis` helper & `ios bridge` for WSL2 `vphone-linux` |
| **macOS** (`arm64` / `amd64`) | Cocoa / Metal (CGO) | Unix Socket | Registers & launches `vphone-cli`, connects via explicit loopback forwarding |
| **Linux** (`amd64` / `arm64`) | X11 / XCB + Vulkan + Pango/Cairo | Unix Socket | Native `vphone-linux` lifecycle, QMP powerdown & direct `AF_VSOCK` `vphoned` client |

## 🚀 Build

Requires **Go 1.26+** and **Python 3** (for portable packaging). All Go dependencies are vendored in `vendor/` for reproducible offline builds and CI.

```sh
go test -mod=vendor ./...
go vet -mod=vendor ./...
go run -mod=vendor ./cmd/sinapis
python3 scripts/build.py
```

- Linux GUI requires X11/XCB, Vulkan, and Pango/Cairo development libraries.
- macOS GUI requires CGO and Xcode Command Line Tools on macOS (development builds are currently unsigned/unnotarized).
- Windows GUI uses native Win32/Direct3D/DirectWrite with `CGO_ENABLED=0`.

## 📖 Usage

### Managing an Existing `vphone-linux` VM (Linux / WSL)

```sh
sinapis doctor
sinapis vm create --name myphone --directory /absolute/vm --runtime /absolute/vphone-linux --cid 3
sinapis vm list
sinapis vm start <VM_ID>
sinapis vm log <VM_ID>
sinapis ios health --endpoint vsock://3:1339
sinapis ios install --endpoint vsock://3:1339 --launch ./Example.ipa
sinapis vm stop <VM_ID>
```

- `vm create` currently registers an existing provisioned bundle; it does not generate guest firmware.
- Closing the GUI does not stop the daemon or its external engine. Sinapis never substitutes a global process kill for a confirmed shutdown.

### Windows UI → WSL2 Bridge

Start the provisioned VM inside WSL2, copy `wsl/sinapis` to the WSL Linux filesystem, and run:

```sh
chmod +x ./sinapis
./sinapis ios bridge --endpoint vsock://3:1339 --listen 127.0.0.1:1339
```

With WSL localhost forwarding enabled, connect the Windows UI to `http://127.0.0.1:1339` and select Windows-local `.ipa` files for streaming installation.

### Runtime Recipes & Cache

```sh
sinapis recipe list
sinapis runtime fetch --proxy http://127.0.0.1:7890 ios-vphone-macos
sinapis cache list
sinapis cache remove <SHA256>
```

Without `--proxy`, standard `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` environment variables apply. Explicit proxies also support `socks5://` and `socks5h://`. Downloads are only committed after SHA-256 verification.

## 🧪 Known Limits & Validation

Automated firmware provisioning, the full creation wizard, macOS VZ lifecycle integration, saved guest memory, embedded display console, MCP, and CPU translation are not yet implemented. See [docs/validation.md](docs/validation.md) for the exact boundary between synthetic protocol tests, CI builds, and physical host verification.

## 🔗 Upstream Projects & License

Sinapis integrates the following upstream projects via external commands and local IPC (external engines are not bundled):

- [Kuddev/mujica-ui](https://github.com/Kuddev/mujica-ui) — Apache-2.0
- [Lakr233/vphone-cli](https://github.com/Lakr233/vphone-cli) — MIT
- [YahiaAngelo/vphone-linux](https://github.com/YahiaAngelo/vphone-linux) — MIT (submodules carry their own licenses)
- [QEMU](https://www.qemu.org/) / [YahiaAngelo/qemu-vphone](https://github.com/YahiaAngelo/qemu-vphone) — GPL-2.0

See [NOTICE](NOTICE) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for full attribution and vendored license texts. Licensed under the [Apache License 2.0](LICENSE).
