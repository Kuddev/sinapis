# APFS preparation helper

The Windows preparation path needs to inject SSH tools into an unsealed APFS
restore ramdisk. This helper compiles the existing Linux APFS implementation
with LKL's native Windows host backend. It operates on a task-owned image in a
separate process and exchanges bounded file requests over stdin/stdout. It does
not install a kernel driver or require administrator privileges.

The process exposes only the selected filesystem image. Guest absolute symlinks
resolve inside that image through LKL chroot. File writes unlink the old regular
file before creating its replacement, preserving other hard links in stock
ramdisks. The caller supplies a disposable copy and publishes it only after the
worker exits successfully and the output is checked.

The initial implementation is under development. Native build and APFS image
round-trip validation are required before it can enter the component catalog.
Source pins, the GPL-2.0 licenses and corresponding modified sources accompany
any distributable build.
