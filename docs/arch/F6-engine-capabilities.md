# F6: engine capability authority

`internal/engine.Capabilities` is the authority for implemented engine operations.
The runtime UI applies lifecycle availability to that set; it does not derive
pause/snapshot/input support from an engine-name condition in view code.
Capabilities cover lifecycle, disk/full snapshots, cloning, CPU/GPU frame sharing,
embedded consoles, touch/key/text input, vsock, GPU acceleration and network policy.
Unsupported capabilities include a concrete unavailable state.

A native runtime whose manifest lacks graphics cannot advertise a graphical
start. The presence of the framebus library does not turn on frames.shm: the
renderer must actually publish the versioned frames. Full-state snapshots remain
unavailable until the device-state restoration requirements in F9 are met.
Manifest reads reject non-regular files, oversized content and trailing JSON.

One daemon-owned process per VM retains package and disk ownership. Windows
native guest RAM uses the section-backed memory object; Linux uses an explicit
shared file mapping. The existing QMP request/reply interface drives lifecycle.
Version negotiation for future engine extensions must precede invoking them.
