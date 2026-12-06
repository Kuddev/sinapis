# Native iOS build helpers

The package owns host-side primitives that run on Windows, Linux and macOS.
It does not invoke WSL, a shell or a host APFS mount.

- `CreateBundle` creates schema-2 configuration and sparse disk/NVRAM/SEP storage,
  with selected CPU/RAM/disk resources, D47AP screen geometry and a fresh ECID. The Sinapis receipt
  records 120 Hz by default; `gfx-res` remains `WxH`, and QEMU receives the
  refresh rate through its separate display-mode argument. It copies ROMs from an
  explicitly supplied runtime and refuses an existing VM directory. It does not
  write an upstream `.create-state` completion marker.
- `ConfigureBootNVRAM` validates Apple NVRAM bank checksums before switching
  auto-boot and clearing restore arguments. `ConfigureDisplayScaleNVRAM` sets
  iOS 26's LLB scale to match the selected pixel resolution, requiring exactly
  one recognized instruction sequence. `FlipRootSnapshots` renames verified
  APFS root-snapshot metadata offline with a durable replay journal; the caller
  holds the stopped VM's ownership lock throughout.
- `InstallGuestFiles` uploads prepared CFW files through authenticated SFTP,
  verifies expected original files and uploaded readback hashes, then replaces
  each file atomically. Host tools prepare/sign the payload before this step.
- `OpenAPFSImage` owns a native worker for a disposable image, with streamed
  file reads/writes and bounded replies. Cancellation or malformed responses
  invalidate the session; `Close` retains that failure even if the worker exits
  successfully. Callers may publish an image only after a successful close and
  content validation. The worker is implemented under `engine/apfs`.
- `InspectIPSW` checks the BuildManifest product and board identities. The selected
  cloudOS requires `vphone600ap`; a generic iPhone IPSW is not a replacement.
- `ExtractIPSW` reads ZIPs directly with bounded manifests and output size, rejects
  traversal and Windows reserved paths, and exposes `ObservedSHA256` separately
  from `ChecksumVerified`. Only an explicitly supplied expected hash can set the
  latter. Apple restore-ticket validation still belongs to the restore engine.
- `GenerateHybridManifests` ports the reference iPhone17,3 branch of the upstream
  MIT manifest generator. `MergeRestoreTree` combines the selected cloudOS boot
  components with iPhone userland in a dedicated staging directory, preserves
  original manifests and splits the guest device tree. It requires production
  and research identities for both vresearch101ap and vphone600ap. Firmware
  patching and restore-ticket validation are separate subsequent steps.
- `RunFirmware` invokes the separately packaged native firmware helper's
  `patch-firmware` command with the standard preset. The selected VM directory
  must contain exactly one prepared `*Restore*` directory, plus its configuration
  and selected boot ROM. Output from both streams is drained while the process
  runs; cancellation, oversized diagnostic lines and failed exits abort the step.
  An optional new records path receives the helper's patch records. Completion
  records firmware patching; restore and guest readiness use their own results.
- `NewVUSB(net.Conn)` speaks QEMU's `vresearch-vusb` socket protocol. `Reset`,
  `Control` and `Bulk` provide USB transfers without USB/IP or a kernel USB device.
  Its caller owns the socket and the matching VM. Cancellation closes the stream
  so unnumbered late replies cannot be reused by another transfer.
- `NewSFTP(ctx, net.Conn)` speaks SFTP v3 over a previously authenticated SSH exec
  channel for `/usr/libexec/sftp-server`. The ramdisk's Dropbear has no SFTP
  subsystem entry. The SSH owner binds the connection to the selected guest/ECID;
  this package handles file reads, exclusive writes, attributes and directory
  enumeration without sshfs/FUSE. `CopyTree` copies a bounded guest subtree to a
  new local directory with per-file observed hashes; `Rename` replaces a file
  only with an advertised POSIX atomic-rename extension.

- `ConfigureMux` discovers the selected RestoreOS USB interface and its bulk
  endpoints from descriptors. `NewUSBMux` negotiates Apple USB mux v2 and opens
  guest TCP streams with bounded receive windows and 32 KiB USB packets.
  `ServeUSBMux` exposes the standard usbmuxd plist ListDevices / Listen / Connect
  protocol on a loopback listener for native libusbmuxd clients. The server only
  presents its selected virtual guest; its owner supplies identity and lifetime.

The native restore pipeline must still port the firmware patch sets, start the
SSH ramdisk, and apply guest filesystem changes. `engine/restore` supplies the
libirecovery virtual transport overlay; the RestoreOS connection uses the
USBMux interface above. These helpers do not report those
stages as complete. Extracting the GPU driver without a host APFS mount requires
restoring stock cloudOS, booting an SSH ramdisk over that disk, mounting its System
volume inside the ramdisk, and copying the driver over SFTP. Stock cloudOS itself
has no assumed SSH service.

## Provenance and replaceable boundaries

| Component | Pinned source | Terms and role |
| --- | --- | --- |
| Sinapis native helpers | This package | Go code maintained by Sinapis; MIT-derived bundle/protocol adaptation retains `NOTICE` |
| vphone-linux scripts and Linux shims | `YahiaAngelo/vphone-linux@5c4e0ec33c0189ee10d484d965848b3b9d37e39f` | MIT; source of bundle format, virtual USB framing and ramdisk file-access behavior; can be replaced behind these native interfaces |
| vphone-cli firmware/restore | `Lakr233/vphone-cli@36bb0e562c0468aca98451c118eef86b2b7084ea` | MIT top-level; embedded restore and recovery C components retain their own licenses; portable patch and restore logic needs native platform adapters |
| qemu-vphone | `YahiaAngelo/qemu-vphone@be35519d2e04bef43d378d251748f8ae108775f5` | Upstream licensing summary identifies GPL-3.0 overall and AGPL-3.0 Apple-platform components, with inherited QEMU per-file terms; external engine remains a separate replaceable process |
| reims-vgpu | `YahiaAngelo/reims-vgpu@3b74486dd6dd876625ac8985e7bb866b682f223a` | GPL-2.0-or-later OR LGPL-3.0-or-later; GPU command execution |
| metal2vulkan | `YahiaAngelo/metal2vulkan@6adfad109541dcfe2a103569eabdfb34bc7c4cf0` | GPL-2.0-or-later OR LGPL-3.0-or-later; Metal translation |
| OpenAVB / OpenSEP | User's selected verified runtime | Separate upstream licenses, including APSL parts as described by vphone-linux; not shipped by this package |
| Apple IPSWs / GPU driver | User's local download from Apple | Downloaded/prepared locally; not committed or bundled here |

The fixed source references are protocol evidence, not commands to execute.
Renaming UI labels or replacing an adapter does not remove upstream notices.
The exact runtime distribution must carry the corresponding source and license
materials for the components it ships.

## Native restore integration points

At vphone-cli commit `36bb0e5`, the C implementation lives under
`VPhoneExecutable/VPhoneCommand/VPhoneRestore/`:

- `MobileRecoveryCore/libirecovery.c`: `irecv_usb_control_transfer`,
  `irecv_usb_bulk_transfer`, device enumeration and ECID selection need a socket
  transport backend. Its existing Windows branch uses physical USB
  `SetupAPI`/`DeviceIoControl`; MSYS2 packages alone do not expose a virtual guest.
- `MobileRestoreCore/Bridge/vphone_restore_bridge.c`: restore progress and logging
  callbacks. Replace Darwin's `funopen` stdout bridge for a native Windows build.
- `MobileRestoreCore/Transfer` and `Recovery`: retain Apple TSS/restore semantics;
  replace USB transport and platform file handling at the boundary.

## USB mux protocol references

The Go mux transport is an independent protocol implementation. Wire layout,
version negotiation and window scaling were checked against
`libimobiledevice/usbmuxd@78a75a31a6c016782a7aeb82cc14b331a7adbc83`:
`src/device.c`, `src/client.c`, and `src/usb.h`. No source from that GPL project is
compiled or copied into this Go package. Native `libusbmuxd` selects the listener
through `USBMUXD_SOCKET_ADDRESS=127.0.0.1:PORT` on Windows as on Linux.

The complete chain is: selected QEMU virtual socket → VUSB → ConfigureMux →
USBMux → loopback usbmuxd plist server → native libimobiledevice restore client.
The owner must reconnect this chain after the guest changes USB mode.

`NewRestoreTransport` owns the QEMU VUSB channel and exposes two loopback
endpoints to the restore helper. A recovery connection leases the channel until
it closes or the guest resets its USB driver. Between leases, the owner probes
descriptors every 250 ms and starts USB mux only after finding its RestoreOS
interface. The persistent usbmuxd listener publishes Attached/Detached events
across mode changes and rejects stale device IDs. Cancellation closes both
listeners, pending transfers and guest TCP streams.

`RunRestore` executes the native restore core with explicit ECID, prepared
manifest, cache and loopback virtual-USB/usbmux endpoints. It captures bounded
output from stdout and stderr separately, validates structured progress and
propagates nonzero exit/cancellation. Lines are limited to 64 KiB. Once the helper
exits or is cancelled, inherited output pipes have a two-second drain deadline;
an incomplete drain is reported as an error.
The owner must provide a prepared firmware tree and reconnect virtual transports
when the guest switches recovery modes. A process start is not restore success.
