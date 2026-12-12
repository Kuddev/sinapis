# Native APFS preparation worker (implementation in progress)

The existing Linux installation prepares an SSH ramdisk by mounting a disposable
copy of the stock APFS restore image and injecting its tools. Windows lacks the
corresponding operation. The existing Go restore and SFTP installation stages
already run independently of a host mount, but require this ramdisk first.

The selected implementation compiles `linux-apfs-rw` with LKL's Windows host
backend in a separate native executable. LKL supplies filesystem APIs inside that
process; the host opens only the selected image file. This reuses the same APFS
writer as the Linux preparation flow without installing a Windows filesystem
driver, requesting administrator privileges, or moving iOS execution to another
operating environment.

The Go task owns image copies, downloads, credentials, child lifetime and
publication. A bounded stdin/stdout protocol provides stat, read, write, mkdir,
symlink, unlink, sync, readlink, rename and directory listing. Operation 10
opens a directory without following a final symlink and returns NUL-terminated
child names (excluding dot entries). The worker buffers at most 16,384 names
and 256 KiB, rejecting the whole listing on overflow or read failure. Go
validates and sorts names before looking up each child's mode and size.
The worker restricts its internal root to the image,
has no network device, and sends diagnostics to stderr. A failed worker leaves
the disposable image unpublished. Native binaries and matching modified sources
must include the LKL/Linux and APFS GPL notices.

The read-only Go APFS parser cannot provide ramdisk injection. Importing an
already prepared VM does not exercise the requested installation flow. Building
a whole guest operating environment solely for filesystem access would add an
extra lifecycle and storage system; the filesystem worker keeps this operation
within a single native child process.

The Go session validates reply sizes and retains transfer, cancellation and
protocol failures through `Close`, including when the worker later exits zero.
Missing-file lookups leave the stream reusable. Successful close requires the
worker to flush and unmount; an interrupted image must remain unpublished.

The pinned LKL Win64 build uses an LP64 Cygwin-target compiler for its kernel
and MinGW for the native host adapter. The kernel's pointer-sized `long` cannot
be replaced with Windows' 32-bit `long`. Its pinned `win64-toolchain.sh` supplies
the matching compilers and patched PE/COFF binutils. The final executable uses
the Unicode Windows entry point so paths do not pass through an ANSI code page.

On 2026-12-06, the native Linux build and seven real APFS image checks passed.
The checks format an empty 512 MiB image with Ubuntu's `mkapfs`, stream binary
files through the worker, reopen the image to verify persisted bytes and modes,
and cover symlinks, missing files, read-only mode and malformed input. These
authored images contain no Apple data. Go child-process protocol tests also
pass under race detection. Windows image verification is pending; the worker
is not yet in the automatic component catalog or enabled in provisioning.
