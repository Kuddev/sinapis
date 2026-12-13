# F9: snapshot and fork contract

The native iOS core supports QMP pause/resume. Pausing keeps RAM allocated.
Apple-GFX and native vsock have migration patches. A full restore still
requires a compatible engine, migratable devices and snapshot support on
every writable drive. The stock iOS layout includes writable raw storage;
its manifest does not enable warm start.

## Warm slots

On a compatible running QEMU VM, use a slot from 1 to 8. These commands
operate on the QEMU inventory, so no host index can outlive a disk rollback.
Saving an occupied slot fails. Restore and start roll back disk and RAM.

```sh
sinapis vm snapshot create --warm-slot 1 VM_ID
sinapis vm snapshot list --live VM_ID
sinapis vm snapshot restore --warm-slot 1 VM_ID
sinapis vm stop VM_ID
sinapis vm start --warm-slot 1 VM_ID
sinapis vm snapshot delete --warm-slot 1 VM_ID
```

Start passes the tag directly to QEMU before guest execution. A missing
tag or incompatible image fails startup. The start response confirms
process creation; guest readiness is reported separately.

## Linked cold clones

Stop the native source. Choose an unused destination on the same filesystem.
The source snapshot must directly reference a single relative backing file:
`Disk.img` (raw) or `Base.qcow2` (compressed template).

```sh
sinapis vm snapshot create --directory SOURCE --runtime RUNTIME --name ready
sinapis vm snapshot clone --directory SOURCE --runtime RUNTIME --name ready --target CLONE
sinapis vm create --directory CLONE --runtime RUNTIME --name lab --cid 42
sinapis vm snapshot restore --directory CLONE --name clean
```

Register the new bundle with its own unused CID and matching hardware.
Stop the clone before resetting it. Clone creation checks the saved overlay
SHA-256, so its verification time scales with that overlay, not virtual disk
capacity. Only the base and saved qcow2 parent are hard-linked. Keep
both immutable; do not run offline tools against either shared file.
Deleting the source snapshot unlinks its name without invalidating the clone.
The clone has private boot state, an independent qcow2 leaf and a `clean`
reset point. Reset restores this small leaf and sidecars. It does not
transfer live RAM or QEMU snapshot tags into the new leaf.

Cold restore needs space for a staged copy of the saved layer and sidecars.
It checks the base capacity and computes the layer SHA-256 while copying.
Until staging succeeds, the active files stay unchanged. Once replacement
starts, a pending directory blocks native boot and snapshot deletion.
If interrupted, repeat the same restore command with the original snapshot.
Sinapis verifies both replaced and pending files before finishing the switch.
Keep the snapshot and `.sinapis-restore-pending` directory intact until then.

For ARM64 UEFI bundles, a cold snapshot also saves the private 64 MiB
`QEMU_VARS.fd` bank. Its SHA-256 is verified before publication and again
when resuming an interrupted restore. The read-only `QEMU_EFI.fd` stays
in the bundle. Snapshots without a VARS digest cannot restore a UEFI VM.

On Windows and Linux the active qcow2 layer requests discard and zero
detection with unmap. This can reclaim clusters after guest TRIM or zero
writes. A guest file deletion alone need not issue either operation.
Blocks retained by a snapshot remain allocated until it no longer needs
them. Raw recovery disks and firmware storage keep their previous policies.

## Compressed templates

Create a trusted cold snapshot as above. Use a clean, signed-out device:
the copy includes all guest data and boot identity. Keep the template private.

```sh
sinapis vm snapshot pack --directory SOURCE --runtime RUNTIME --name ready --target TEMPLATE
sinapis vm snapshot clone --directory TEMPLATE --runtime RUNTIME --name clean --target CLONE_A
sinapis vm snapshot clone --directory TEMPLATE --runtime RUNTIME --name clean --target CLONE_B
```

`pack` converts the selected snapshot to standalone qcow2 v3 with 64 KiB
clusters and zstd compression. Use `--compression zlib` for an engine without
zstd. The tool needs free space for the compressed output on the same volume.
It verifies the qcow2 structure, virtual capacity and guest-visible contents
with qemu-img before publishing the new directory. The source stays intact.
No guest files, including frameworks and application resources, are removed.

The template has a read-only backing disk, a private `Disk.qcow2` leaf and a
`clean` reset snapshot. Create siblings directly from that template; linked
clones are not templates themselves. The siblings keep their hard links if
the template directory is moved or deleted. Do not move individual backing
files. Each instance still needs space for private firmware state, its reset
snapshot, and subsequent guest writes.

## Migration invariants

A full snapshot must capture guest-visible GPU registers, MMIO state,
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
