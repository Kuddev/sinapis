# F9: snapshot and fork contract

The native iOS core currently supports QMP pause/resume of a live process.
`apple-gfx` blocks full migration, and the native vsock device also requires a
versioned migration implementation before a full snapshot is available. The
engine declares full-state save/restore unavailable. Pausing keeps guest RAM
allocated; it is not a disk-backed suspend image.

A future full snapshot must capture guest-visible GPU registers, MMIO state,
interrupt masks/pending interrupts, command queue heads/tails, fences and resource
identities. At a quiescent boundary it must drain submitted host work, record the
completed fence values, pin guest memory mappings and serialize guest resources.
Host Vulkan/D3D/Metal handles are never persisted as reusable handles.

Restore allocates fresh host objects, restores guest mappings and register state,
replays resource creation from the recorded descriptors/data, reestablishes queue
and fence state and only then re-enables interrupts and command processing.
Replay must reject an incompatible device schema or renderer feature set before
resuming CPUs. A lost-device condition during save leaves the previous snapshot
intact and does not publish a new tree node.

Snapshot nodes use the F3 versioned tree. Disk-only nodes reference an immutable
base plus the VM's qcow2 overlay. Full nodes additionally name the memory image.
Fork creates a new UUIDv7 package and new writable overlays, retains the shared
base through F4 references, and assigns fresh runtime transport identities. It
cannot share mutable NVRAM or an active writable overlay with its parent.

Windows guest RAM uses a pagefile section owned by the engine; a renderer must
duplicate the section handle while retaining its MemoryRegion owner. Linux uses
shared mappings/memfd. No guest memory is placed on the Go heap. The full snapshot
capability stays false until save/restart/restore tests reproduce guest registers,
GPU resources, queues and visible output, including interrupted-save failures.
