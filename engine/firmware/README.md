# Native firmware helper

`sinapis-firmware` retains the pinned vphone-cli firmware patch catalogue and
vphone-linux portability shims in a separate native process. Go owns downloads,
VM lifetime, progress, cancellation, restore transport and installation.

The Linux helper contains the upstream preparation and patch commands. The Windows
component helper exposes `im4p-create`, `im4p-extract`, `im4p-repack` and `patch-component` for TXM,
iBSS, iBEC and base/CFW kernels. Both run as native processes. Complete Windows IPSW
assembly, mounted filesystem patching and guest restore remain separate integration
work. Builds download source code; guest firmware is supplied by the caller.

Windows uses [Swift 6.4.1](https://www.swift.org/install/windows/) and MSVC C
dependencies from the pinned vcpkg baseline in `portable/vcpkg.json`. The dedicated
workflow packages the executable, its DLL closure, licenses, matching sources and
validation reports. It repeats the component checks after moving the runtime to a
path with spaces and Chinese characters and removing build tools from `PATH`.

The component commands require a nonempty input and a new output in an existing
directory. `patch-component` accepts IM4P by default, or explicit `--format raw`,
and writes raw patched bytes. `kernel-cfw` requires `--target-os`; the helper rejects
missing patch sites and invalid kernel bounds before writing output. Input and
decompressed payloads are limited to 512 MiB. Example:

```powershell
sinapis-firmware.exe im4p-extract --input txm.im4p --output txm.raw
sinapis-firmware.exe patch-component --component txm --format raw --input txm.raw --output txm.patched
sinapis-firmware.exe im4p-repack --input txm.im4p --payload txm.patched --output txm-new.im4p
```

`kernel-cfw` selects the pinned keybag-unlock compatibility patch for iOS 26.6 and
later 26.x releases, as well as iOS 27. Earlier 26.x targets retain their original
scalar-count check.

`im4p-create` makes a new container with the specified description and compression
(`none`, `lzss` or `lzfse`). It does not carry metadata from a previous container;
restore integration must preserve required PAYP properties and manifests. Encrypted
IM4P inputs are rejected. Synthetic component checks are recorded separately from
real firmware preparation and restore in the runtime manifest.

Use `im4p-repack` after patching an existing component. It keeps the original FourCC,
description and encoded PAYP/extension fields, replaces the compression record,
and writes iBSS with LZFSE as required by the pinned boot pipeline. Other components
are written uncompressed. Both input files and existing outputs are preserved.

Build on Windows with the pinned Swift toolchain, an x64 MSVC developer shell,
Python 3.12 or newer and the vcpkg dependencies:

```powershell
./engine/firmware/build-windows.ps1 -Work C:/build/firmware -Dependencies C:/deps/x64-windows
```

The source archive retains both upstream archives, the staged component sources,
Swift dependency checkouts, C dependency archives and build scripts. Original
project licenses and attribution accompany the runtime.

Build on Linux with Swift 6.4.1 and the dependencies from the dedicated workflow:

```sh
SINAPIS_FIRMWARE_BUILD=/absolute/build/path bash engine/firmware/build-linux.sh
```

The Linux archive contains two executables sharing the adjacent `lib` directory.
Use `sinapis-firmware` for firmware preparation and
`sinapis-firmware-components` for `ios prepare-guest --firmware-helper`.
Keep the directory together when moving either program.

Before setting relative library paths, packaging checks the component binary
against `portable-checks.json`. It then runs the same synthetic suite from the
moved directory without build-time library paths. The runtime includes
`build-checks.json` and `relocated-checks.json`; only the relocated report
identifies the shipped component binary. Real guest boot is tested separately.
