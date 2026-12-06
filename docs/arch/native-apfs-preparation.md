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
symlink, unlink and sync. The worker restricts its internal root to the image,
has no network device, and sends diagnostics to stderr. A failed worker leaves
the disposable image unpublished. Native binaries and matching modified sources
must include the LKL/Linux and APFS GPL notices.

The read-only Go APFS parser cannot provide ramdisk injection. Importing an
already prepared VM does not exercise the requested installation flow. Building
a whole guest operating environment solely for filesystem access would add an
extra lifecycle and storage system; the filesystem worker keeps this operation
within a single native child process.

Build and actual APFS read/write checks are pending. The worker is not yet in
the automatic component catalog or enabled in provisioning.
