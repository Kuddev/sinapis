# Sinapis native iOS engine

This package builds `qemu-system-aarch64.exe` directly for Windows x86-64 with
MSYS2 CLANG64. It contains the `vresearch101` board, Apple GXF/SPRR CPU model,
virtual USB restore transport, Apple-PV renderer and a loopback QMP control channel.
Source revisions are fixed in `sources.json`; each package
contains a manifest and accompanies the exact patched QEMU source archive.

The current build gate runs an authored four-byte A64 loop on `vresearch101` and
verifies `query-status`, `cont`, `stop`, and `quit`. The gate contains no Apple
firmware, IPSW, kernel, or guest disk. Passing it proves that the native CPU/board
and QMP core run; it does not mark iOS boot or graphics as verified.

The current x64 performance contract and verified upstream defaults are recorded
in [native performance](../../docs/native-performance.md). PAC, GXF MMU indices,
VirtIO, host AES/FP and translation tuning already exist in the pinned engine;
do not duplicate them or infer end-to-end speedups from a flag being present.

An additional authored bare-metal A64 guest exercises the userspace virtio-vsock
device on `virt`: CID/configuration, three queues with 256 entries, bidirectional
packets, a split receive buffer, 16 MiB of backpressured data, malformed transmit
rejection, device reset and invalid CID rejection. Both smoke reports are required
for packaging and are included in the artifact. These tests use no iOS software.

The native frame publisher gate exercises the production C publisher with real
shared mappings: scaling, opaque alpha, pinned slots, frame-rate limits, idle
subscriptions and mode changes. Its clock and QMP notifications use test fixtures.
`display-smoke.json` records the host platform and hashes of the tested source;
Windows packaging requires a passing Windows report matching the current source.
Changes to the frame ABI or publisher probe also trigger the native engine workflow.

The Apple-PV gate creates the real graphics and IOSurface devices over Windows
section-backed RAM, queries the display through QMP and exercises pause/resume.
CI uses the pinned Mesa lavapipe CPU driver in `windows-graphics.json`. Packaging
repeats board and graphics initialization from the relocated directory with the
build-tool paths removed. The package includes both reports, renderer provenance,
its exact source archive and the Vulkan loader. Users supply their host Vulkan
driver; the CI driver is not part of the engine package.

For a workstation, use `vulkan-probe.py --driver hardware` to require a real GPU
with host-pointer import and graphics/compute queues. The default `mesa-ci` mode
continues to require the pinned software CI driver. Add `--log FILE` to
`smoke.py --graphics` to retain the renderer's actual device selection; neither
enumeration nor a successful initialization is a real iOS-frame measurement.

## Build

Run `.github/workflows/ios-engine.yml` to build the Windows renderer and engine
from the same checkout. CI compares both renderer archives with the SHA-256
digests from the producing job and records the run ID and hashes in the packaged
build inputs. CI compiles Fastmem support. Its runtime setting remains off
unless explicitly enabled as described in [Windows Fastmem](../../docs/architecture/windows-fastmem.md).

For a local build, install the workflow's MSYS2 CLANG64 packages and execute
`scripts/ios-engine/build-windows.sh` with `SINAPIS_ENGINE_BUILD` pointing
to a new directory without spaces. Set `SINAPIS_RENDERER_ARTIFACT` to the verified
download from the pinned run and `SINAPIS_RENDERER_PREFIX` to its extracted runtime.
The engine links its MinGW import library and reuses the separately built DLL.
Artifacts contain native DLL dependencies,
their license files, the QEMU source, build inputs and SHA-256 sums. The workflow
uploads CI artifacts and does not create a public release.

Linux builds select GCC's target-specific `gcc-ar` and `gcc-ranlib` wrappers
when available. They load the GCC plugin when indexing LTO archives.
For a standalone cross-build, export `CC` and source
`scripts/ios-engine/gcc-lto.sh` before QEMU configure. Existing `AR` and
`RANLIB` settings take precedence. If changing tools in a configured build,
regenerate Meson's tool definitions and rebuild the affected archives.

On shared Linux builders with a finite cgroup v2 memory limit, run heavy
checkouts and builds under the memory guard. For example,

```sh
python3 scripts/ios-engine/guard-build.py --reserve-mib 1024 -- python3 scripts/ios-engine/renderer/prepare.py WORK
python3 scripts/ios-engine/guard-build.py --reserve-mib 1024 -- bash scripts/ios-engine/build-linux.sh
```

The guard checks the smallest remaining allowance across the current group
and its visible parents before starting and every 100 ms during the build.
It counts tmpfs and file cache. At the reserve it skips or stops its own
process group and exits 125. Choose a reserve that covers allocation bursts
between samples. A missing or unlimited hierarchy fails the guarded command.

When inactive disk cache repeatedly stops a build, `--credit-clean-mib 256`
allows up to 256 MiB of reclaimable cache in the estimate. The option is
capped at half the reserve. Shared memory, dirty pages and pending writeback
remain charged. Missing statistics give zero credit.

## AArch64 NEON on x86-64

TCG uses packed integer sums for byte ADDV, UADDLV and SADDLV. With AVX2
it also accelerates TBL, TBX, EXT.16B, ZIP, UZP and TRN by default.
Set `SINAPIS_TCG_NEON=table` to keep sums and table lookups including EXT
while using the original ZIP, UZP and TRN translations. Set it to `0` to
disable all these optimizations. The value `permute` selects the default.

Set `SINAPIS_TCG_NEON=1` to also vectorize widening multiply, multiply-add,
multiply-subtract, addition, subtraction and absolute differences with
8- or 16-bit inputs on AVX2. Both vector halves and 16-bit indexed
multipliers are supported. Saturating and 32-bit operations keep their
original translations.

Set `SINAPIS_TCG_NEON=pixels` to also accelerate LD4/ST4 byte interleaving
in system builds without plugins. The packed path requires a single-page
RAM hit with all TLB flags clear. Cross-page transfers and special mappings
retain the original byte access order through SoftMMU.
Sinapis selects `pixels` for the Apple GXF profile on Windows x64. Set
`SINAPIS_TCG_NEON=1` before starting the daemon to compare with the previous
translation path. The engine checks AVX2 support before selecting this path.

FastQVM builds with `SINAPIS_NEON_NARROW` also accept `SINAPIS_TCG_NEON=narrow`.
The new mode includes `pixels` and packs integer narrowing operations with
8- and 16-bit results. The test checks both destination halves, overlapping
registers, rounding at the limits, and sticky saturation in FPSR.QC.

For a paired comparison on one host, pass the same FastQVM executable twice.
The runner alternates `pixels` and `narrow` for neon-narrow, `1` and `pixels`
for neon-pixels, `permute` and `1` for neon-wide, or `0` and `1` for the
other NEON tests. It checks the workload signature in both modes.

```sh
python3 scripts/ios-engine/tests/tcg-compare.py neon-narrow "$FASTQVM" "$FASTQVM" --apple --no-pmu --jit report
python3 scripts/ios-engine/tests/tcg-compare.py neon-pixels "$QEMU" "$QEMU" --apple --no-pmu --jit report
python3 scripts/ios-engine/tests/tcg-compare.py neon-wide "$QEMU" "$QEMU" --apple --no-pmu --jit report
python3 scripts/ios-engine/tests/tcg-compare.py neon-permute "$QEMU" "$QEMU" --apple --no-pmu
```

## Remaining integration

The Windows build enables Apple-PV under TCG and retains the iOS board's pinned
C API. Device initialization is recorded as `apple_pv_device_verified`; full guest
graphics and iOS boot remain pending until real firmware produces visible frames.

Windows guest RAM can use `-object memory-backend-sinapis,id=ram0,size=8G`
and `-machine memory-backend=ram0`. This backend owns an unnamed pagefile section,
maps it once into QEMU and exposes a borrowed section handle to a renderer that
retains the MemoryRegion and explicitly duplicates the handle. It does not change
the allocator of unrelated QEMU machines. Both board and Apple-PV gates use this
backend; visible iOS frames and input still require guest validation.

The `vhost-vsock-pci` device requires a Linux kernel. A userspace virtio-vsock
transport and native firmware preparation/restore are separate engine components.
The virtual USB controller already supports a QEMU socket chardev, so host-side
restore traffic can use loopback IPC instead of USB/IP.

QMP `stop`/`cont` preserve the live process and RAM. They do not save state to
disk. The current apple-gfx device blocks migration, so memory snapshot restore
must remain unavailable until the graphics device implements state migration.

## Capture a running guest frame

Build the acceptance tool independently of the engine:

```sh
go build -mod=vendor -o sinapis-frame-capture ./scripts/ios-engine/capture
sinapis-frame-capture --qmp tcp://127.0.0.1:4444 --bundle /data/iPhone \
  --output /data/capture-001 --timeout 10m --wait-for-content
# Measure native publications for 10 seconds after capturing the first frame:
sinapis-frame-capture --qmp tcp://127.0.0.1:4444 --bundle /data/iPhone \
  --output /data/sample-001 --timeout 10m --wait-for-content \
  --sample-duration 10s --fps 60
```

Use the selected running engine's local QMP endpoint and an existing VM bundle.
The output directory must be new. The tool uses the production QMP subscription
and shared-frame reader, holds the frame lease while encoding PNG, then releases
it. An optional sampling interval keeps the subscription open before unbinding.
Close the launcher's device view first: the capture shares its display lock and
refuses to replace an active view's subscription.

`--wait-for-content` skips frames containing a single RGB color, including a
black display during boot, until a frame with differing pixels arrives or the
timeout expires. Each skipped frame releases its shared-memory lease immediately.
The report records `uniform_frames_skipped`. Omit the flag to capture the first
published frame regardless of its contents. A logo can satisfy this condition;
identify the guest screen by inspecting the resulting image.

`--sample-duration` starts a timed observation at the first accepted frame.
`sampling` in the report records elapsed wall time, native publisher sequence
increments, received frames, sequence gaps, mapping changes and publications per
second. The initial snapshot and snapshots following a mapping change establish
baselines; a static guest reports zero subsequent updates. Sequence gaps include
publications coalesced by the reader. `--fps` sets the publisher's rate limit
(default 60, range 1–240). The measured rate is subject to that cap. This measures
native frame publications, not the launcher's repaint rate or every application
render before the publisher's cap. Use an animated guest scene for a throughput
measurement. Engine timestamps are also retained. Interrupted sampling retains
the screenshot and partial metrics with `complete: false` and the error.

`sampling.content_intervals` summarizes the time between successive visible
RGB changes using the publisher's monotonic timestamps. It reports the count,
nearest-rank p50 and p95, maximum in milliseconds and the number of intervals
over 33 ms. Repeated images contribute elapsed time. A skipped sequence,
mapping change or non-increasing timestamp breaks the series. The field is
absent when there are no measurable intervals. Use a continuous swipe and
check `sequence_gaps` alongside the timing data. Pauses between separate
animations also contribute to long intervals.

Add `--tap 0.5,0.6` to send a single touch at normalized guest coordinates after
the screenshot. It holds the touch for 80 ms, releases it, and saves the first
visibly changed frame as `after.png`. The report distinguishes QMP acknowledgement
from a visible response and records both elapsed times from touch submission.
No changed frame during the sampling interval produces an error. Cancellation
releases an outstanding touch. Use a static screen with a known target, such as
the Hello app counter; inspect both images to associate the change with the tap.
An unrelated animation can also produce a changed frame. The observed delay
includes frame publication and host receipt, subject to the selected FPS cap.

Use `--swipe 0.5,0.8,0.5,0.2 --swipe-duration 500ms` instead of `--tap` to
sample a bounded upward gesture. Swipe duration accepts 50 ms–10 s and must be
shorter than `--sample-duration`. Moves follow elapsed time at up to 60 Hz;
slow QMP replies advance the position without queueing outdated moves. The report
includes the endpoints, requested duration, actual completion time and accepted
event count. Frame sampling stays active throughout the gesture, and cancellation
releases the last touch position. Inspect `after.png` for the observed response.

`frame.png` contains the engine's published pixels. `capture.json` records its
dimensions, frame sequence, timestamp and PNG SHA-256. A timeout before the first
accepted frame records the error without creating a screenshot. Capture does
not change runtime capabilities;
`ios_boot_verified` remains false because a frame alone does not identify the
foreground app or establish guest-agent readiness. Keep actual guest captures
outside Git; the tool's automated tests use synthetic pixels.
