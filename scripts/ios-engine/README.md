# Sinapis native iOS engine core

This package builds `qemu-system-aarch64.exe` directly for Windows x86-64 with
MSYS2 CLANG64. It contains the `vresearch101` board, Apple GXF/SPRR CPU model,
virtual USB restore transport, and a loopback QMP control channel. No WSL
distribution is used. Source revisions are fixed in `sources.json`; each package
contains a manifest and accompanies the exact patched QEMU source archive.

The current build gate runs an authored four-byte A64 loop on `vresearch101` and
verifies `query-status`, `cont`, `stop`, and `quit`. The gate contains no Apple
firmware, IPSW, kernel, or guest disk. Passing it proves that the native CPU/board
and QMP core run; it does not mark iOS boot or graphics as verified.

An additional authored bare-metal A64 guest exercises the userspace virtio-vsock
device on `virt`: CID/configuration, three queues with 256 entries, bidirectional
packets, a split receive buffer, 16 MiB of backpressured data, malformed transmit
rejection, device reset and invalid CID rejection. Both smoke reports are required
for packaging and are included in the artifact. These tests use no iOS software.

## Build

Run `.github/workflows/ios-engine.yml`, or install its MSYS2 CLANG64 packages and
execute `scripts/ios-engine/build-windows.sh` with `SINAPIS_ENGINE_BUILD` pointing
to a new directory without spaces. Artifacts contain native DLL dependencies,
their license files, the QEMU source, build inputs and SHA-256 sums. The workflow
uploads CI artifacts and does not create a public release.

## Remaining integration

The current core is configured with `--disable-pvg`. The pinned iOS graphics
adapter loads `reims-vgpu` only on Linux/macOS; its Linux guest-RAM file mappings
and GPU subprocess resource ownership need a Windows transport before graphics
can be enabled. The Windows reims graphics library uses a newer C API and cannot
be linked into this adapter without checking and adapting those interfaces.

Windows guest RAM can use `-object memory-backend-sinapis,id=ram0,size=8G`
and `-machine memory-backend=ram0`. This backend owns an unnamed pagefile section,
maps it once into QEMU and exposes a borrowed section handle to a renderer that
retains the MemoryRegion and explicitly duplicates the handle. It does not change
the allocator of unrelated QEMU machines. The native board gate uses this backend;
Apple PV command decoding and Windows presentation remain separate work.

The `vhost-vsock-pci` device requires a Linux kernel. A userspace virtio-vsock
transport and native firmware preparation/restore are separate engine components.
The virtual USB controller already supports a QEMU socket chardev, so host-side
restore traffic can use loopback IPC instead of USB/IP.

QMP `stop`/`cont` preserve the live process and RAM. They do not save state to
disk. The current apple-gfx device blocks migration, so memory snapshot restore
must remain unavailable until the graphics device implements state migration.
