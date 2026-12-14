# Native Apple-PV renderer

The Apple-PV renderer stays pinned to `YahiaAngelo/reims-vgpu@3b74486` with its
matching `metal2vulkan@6adfad1`. The newer Windows renderer removes the Apple-PV
C entry points used by the iOS board, so substituting its library is not ABI
compatible. The existing `rvg_device_*`, `rvg_display_*`, `rvg_frame_*` and
`rvg_iosurface_device_*` call surface must remain available for this board.

## Build inputs

Run `python3 scripts/ios-engine/renderer/prepare.py WORK` from the repository.
The preparer checks both upstream revisions, applies the ordered patch series
and copies the platform overlays. Reusing a tree with a matching patch prefix
is supported. For a conflicting tree, use an empty build directory.

A new development tree leaves 1.41 GiB of upstream validation observations
in Git instead of writing them to the working directory. The renderer build,
fixtures and authored cases remain available. Use `--full-source` in a fresh
directory for upstream validation or source packaging. To expand an existing
development tree, run `git -C WORK/metal2vulkan sparse-checkout disable`
with enough space for the observations.

Build both the runtime and corresponding source archives with
`.github/workflows/ios-renderer.yml`. The Windows engine consumes the artifact
and hashes in `../windows-graphics.json`. Changing the patches alone does not
update that binary. Verify both archives before advancing the pin. Retain
upstream licensing and keep guest images, firmware and GPU captures out of Git.

## Pipeline cache

For graphical launches the daemon derives a directory from the VM identity
and bundle path under the host user's cache root, `sinapis/pipeline-v1/`.
The renderer uses up to 4 GiB of shader and driver data plus 64 MiB of
pipeline replay records per VM. A full hint queue drops new replay hints
without stalling the render thread. Driver cache data is specific to the
adapter, driver version and pipeline cache UUID.

Set `SINAPIS_PIPELINE_CACHE_DIR=off` in the daemon environment to disable
renderer disk caching. An unusable cache directory also selects in-memory
caching. This setting is independent of the graphics driver's own disk cache.
For a cold-cache measurement, stop the VM and clear only its pipeline cache
subdirectory under `sinapis/pipeline-v1/`.

## Asynchronous pipeline predictions

Set `SINAPIS_PIPELINE_ASYNC=1` in the engine environment before launch to let
the guest continue encoding while Vulkan compiles predicted graphics and
compute pipelines. Predictions use background compiler slots until a draw,
dispatch or submission needs them. The existing 4.5 s submission deadline
still applies. Strict mode and `REIMS_VGPU_EXACT=pipeline_waits` or `all` keep
their synchronous behavior.

The setting is off by default. Rebuild the renderer for Linux or Windows
before using it. Compare cold and warm launches separately and check for
`draw-dropped-still-making` and `dispatch-dropped-still-making` when a cold
compile misses its deadline.

## IOSurface snapshots

Build QEMU against the matching renderer headers and deploy the library with
the engine. Apple-PV MMIO snapshot version 2 restores the mapper registers,
cached page addresses, live surface descriptors and CPU-visible host pixels
before restarting the graphics FIFO. Version 1 lacks this state. Create a
fresh snapshot after upgrading. A protected host-only surface or mapper state
larger than 64 MiB prevents saving.

On Linux Vulkan, the mapper image also records the upper bound of GPU virtual
addresses allocated before suspend. Display buffers allocated during resume
stay above that bound so guest tasks can reclaim their original addresses
when their queues restart. The renderer reads earlier version 2 images by
reserving the first 1 TiB of the allocation region. Images with the new
`SNIVA001` header require a renderer with this change.

Run `scripts/ios-engine/tests/vresearch-snapshot.py` with `--qemu PATH` and
`--qemu-img PATH` on Linux. The default ROM checks active scanout, AP and SEP
progress and the vsock stream. Repeat with `--iosurface` to check DMA through
the first and last valid slots after save, in-process load and process restart.
