# Native Windows renderer port (WIP)

The Apple-PV renderer stays pinned to `YahiaAngelo/reims-vgpu@3b74486` with its
matching `metal2vulkan@6adfad1`. The newer Windows renderer removes the Apple-PV
C entry points used by the iOS board, so substituting its library is not ABI
compatible. The existing `rvg_device_*`, `rvg_display_*`, `rvg_frame_*` and
`rvg_iosurface_device_*` call surface must remain available for this board.

The Windows MSVC compile probe ran in Actions `47318191294`. It reached Rust
compilation and identified these initial platform gaps:

- `reims-graphics`: POSIX file-descriptor doorbells, pipe/poll, mmap/munmap and
  CLOCK_MONOTONIC need Windows handle/mapping/wait adapters.
- `reims-vgpu-window`: no Windows native Surface/FrameSink, UI-thread lifecycle,
  cursor and host-screen provider is selected.
- After those dependencies compile, the Vulkan host-memory mapper, window
  surface creation and C memory-file bridge still need their Windows adapters.

The probe fails until the complete library type-checks. It does not change the
native runtime's graphics=false capability or replace the iOS boot gate. The
source preparer checks exact revisions and supports reviewed source overlays in
`overlay/<repository>/`. Retain upstream licensing and do not commit guest images,
Apple firmware or private GPU captures in this directory.

On the current Linux development host, direct checks were killed during Rust
compilation. The bounded build scheduler then reported that no memory remained
available in its shared pool. The Windows probe provides the actionable compiler
errors independently of that host resource limit.
