# Native guest payload preparation

The restored Windows guest needs a patched Preboot device tree and three boot
services before CFW installation. `ios prepare-guest` completes a prepared bulk
payload for iPhone17,3 / iOS 26.6.2 / 23G90 using the pinned native firmware helper.
It consumes captured guest originals and a caller-selected iPhone DeviceTree
donor. Cryptex extraction, the base CFW files and signing precede this operation.

`internal/nativeios` owns the preparation sequence and manifest publication.
`internal/iosbuild` owns the helper command and process lifetime, reusing the
firmware runner's bounded stdout/stderr handling and cancellation. The helper's
existing Swift commands own the binary transformations and signature-page
updates. The CLI runs this local file operation without a daemon or guest.

Preparation first checks the base files, the restored SystemVersion.plist, the
planned payload layout and all required originals. It discovers one Preboot path
from the captured `mnt6` tree. It copies the four originals and donor into a new
private preparation directory; helper processes receive these snapshots. Each
output carries the captured original's SHA-256 as `previous_sha256`. Changed
helper inputs, changed base metadata, helper failure and cancellation prevent
publication.

The final manifest remains beside the base manifest, preserving the relative
paths of the existing multi-gigabyte Cryptex files. Newly generated files live in
a unique `guest-prepared-*` subdirectory. The preparation record includes hashes
of the helper executable, donor, base manifest, SystemVersion.plist and all four
input/output pairs. `loadInstall` and preparation share payload admission checks:
required boot services, file hashes, path conflicts, directory order and alias
targets. Installation independently checks the mounted guest version and
original file hashes before replacing files.

Publication links a fully written, synced manifest into its new destination.
This same-filesystem operation fails on an occupied path, including a concurrent
invocation's output, and requires hard-link support such as NTFS on Windows.
Failure removes only the directory created by this invocation. Success retains
that directory with the final payload. Neither preparation nor publication
changes task inputs, restore receipts, VM disks or installation success state.

Tests use authored bytes and a native child-process fixture, with final outputs
passed through the production installation loader. They cover input validation,
ambiguous Preboot discovery, original hashes, helper failure, missing output,
cancellation, changed snapshots/base metadata and concurrent output publication.
Real Windows guest files and first boot require the preserved installation site
described in the [handoff](../handoff-20261206-native-ios.md).
