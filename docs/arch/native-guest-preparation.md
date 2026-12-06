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

## Binding to a restored task

`task.attach-install` uses the existing `sinapis.v1.Tasks.Run` operation with its
path field and the install permission. The CLI resolves that path before sending
the request. The daemon obtains the task store from its configured data directory;
the client control directory does not select or rewrite task storage directly.

The provision store's optional `InputBinder` holds the execution lock across
validation and commit. The native driver additionally holds the bundle's owner
lock and requires all restore steps completed, installation unfinished and boot
steps untouched. It rechecks bundle identity, the firmware completion digest and
the successful restore receipt before accepting input paths or reading payloads.

The existing input record gains an optional `guest_install_pin`, containing the
SSH tree hash, CFW manifest hash and public host-key fingerprint. The new field
and `guest_install` commit in one atomic replacement. Older records omit the
field and continue through the existing installation checkpoint. A byte-exact
`inputs.before-guest-install.json` backup precedes the replacement. Failure
preserves the original inputs and completed restore; replay with matching inputs
is idempotent. A committed binding leaves the task waiting for explicit resume.

Installation revalidates the completed restore before it creates its first
installation checkpoint, including when the task runner skips an already
completed restore step. A changed directory, ECID, firmware receipt or bound
payload fails before ramdisk launch. Password contents never enter task records.
