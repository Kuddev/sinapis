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

## Recovering Cryptex inputs

`ios fetch-cryptex --version 26.6.2 --directory DIR` accepts the original
iPhone tree or the merged restore tree, where the original manifest is named
`iPhone-BuildManifest.plist`. Existing directories are verified locally, never
repaired in place. If the directory does not exist, this command uses the
bundled Apple URL, checks iPhone17,3 / d47ap / 23G90, then fetches just the
original manifest and the two Cryptex OS images by HTTP Range. A per-target
lock protects resumable partials. This does not replace the complete iPhone
tree during a normal restore, unpack the SystemOS archive or modify a VM.

The pins in `internal/nativeios/cryptex.go` are SHA-256 hashes of uncompressed
ZIP entries. They were computed from the
[23G90 IPSW](https://updates.cdn-apple.com/2026SummerFCS/29d685ce-f70d-45a0-9823-b1cd115f3927/iPhone17,3_26.6.2_23G90_Restore.ipsw)
after checking 11,254,382,122 archive bytes against Apple's
`x-amz-meta-digest-sha256` value
`8c730c684c00c0f149d6654cdbbdab29be2ace8dc3a79dac8582f098245aaae1`.
For a new build, check the whole archive and original BuildManifest, identify
`Cryptex1,SystemOS` and `Cryptex1,AppOS` for the matching board, and derive
new member pins. The manifest's SystemOS Digest does not match the SHA-384
of the full AEA file. A selective download verifies member pins, not the
whole archive or any restore ticket.

## Capturing restored inputs

`ios capture-originals --vm VM --directory PARENT --apfs-helper EXE`
holds the VM owner lock and opens the raw GPT disk read-only. Volume indices
are discovered rather than inferred from device numbers. For 23G90 the active
Preboot identifier selects the DeviceTree; the System volume supplies six
files and the original Cryptex link targets. Each successful invocation returns
a separate `originals` directory for `ios prepare-guest`. The hashes in
`capture.json` describe the captured bytes, not a signing receipt.

Read access does not imply offline write support. The pinned LKL driver can
read a sealed System volume, but guest installation on that volume requires
the SSH recovery path.

## Extracting raw Cryptex volumes

`ios extract-cryptex` reads one unmounted 23G90 APFS image with the native
worker. AppOS uses the original member hash. The unpacked SystemOS SHA-256
`d25e57ed80c689ddc2ccc5d00be36745af6bd7accf54bc1eb98513c5eef43963`
was computed from 5,253,365,760 bytes after unpacking the verified 23G90 AEA
with [ipsw v3.1.758](https://github.com/blacktop/ipsw/releases/tag/v3.1.758).
Both pins are mandatory. An optional caller digest cannot override them.
The expected file counts and logical
byte totals come from the [23G90 handoff](../handoff-20261206-native-ios.md).
These totals catch partial listings; they do not authenticate the source.

Each invocation adds a new Cryptex subtree to a bulk manifest. Numbered host
files avoid Windows reserved names and case collisions. The original guest
paths, file modes and aliases remain in the manifest, with directory modes
in a separate source record. No host symlinks are created. The optional
`--replace-link` must match the actual restored link at installation time.
Before publication the worker must close cleanly, the source image must still
match its hash and all files including existing sources must pass readback.
Publication uses a new hard link beside the input manifest. A failed or
concurrent invocation removes only its own staging directory.

With `--stream` the manifest and image must share a filesystem. The worker
hashes each file without writing a numbered host copy. Each entry records
`source` (a relative hard link to the raw volume) and `apfs_path` (its absolute
path inside that volume). Keep the image immutable: the link is not a snapshot.
The 16 MiB staging check covers metadata, not guest storage. A single manifest
can also include materialized files. Both offline and SFTP installation check
the pinned volume and read files through a read-only helper supplied by the
task's `apfs_helper`. Pass the same executable to `ios prepare-guest --apfs-helper`.
Use a worker built with the bounded LKL decompression buffer for SystemOS.

Set `SINAPIS_TEST_APFS_HELPER`, `SINAPIS_TEST_APPOS` and
`SINAPIS_TEST_APFS_IMAGE` (a blank APFS fixture) to run the optional
`TestCryptexAppOS` tests in `internal/nativeios`. All writes go to temporary
copies. The tests cover concurrent publication, merging, offline installation
and verification after reopening the scratch volume read-only.
With the same helper, `SINAPIS_TEST_SYSTEMOS` selects an unpacked raw volume
for `TestCryptexSystemOSLayout`. The test verifies the image digest and the
complete install layout, including the two-hop libstdc++ link, without
materializing the file tree. Alias resolution is bounded at 32 hops and must
end at a file or subtree supplied by the manifest.
Set the test temporary directory on the same filesystem as the raw image
to run `TestCryptexSystemOSStream`, which decodes and checks all 2,100 files
twice, including the large compressed dyld cache shards.

## Independent compressed sources

`ios extract-cryptex --zstd` compresses each regular file of at least 64 KiB
into its own checksummed Zstandard frame with a 2 MiB window. Smaller files
remain plain. Extraction checks free space incrementally and verifies decoded
content before publishing the new manifest. The raw APFS image remains
untouched; the compressed output has no hard link back to it.

The optional `zstd_bytes` field is the exact stored length and cannot be
combined with `apfs_path`. The existing `bytes` and `sha256` fields always
describe the original guest bytes. Validation, offline installation and SFTP
use the same bounded reader. It requires full consumption, a valid trailer
and no extra decoded bytes. Each source session retains at most one idle
decoder, so concurrent transfers never share a mutable decoding window.
No other member needs to be decoded to retry an individual upload.

## Staging the graphics driver

`ios stage-graphics` uses only local files. For cloudOS 26.4 the pinned
[Apple archive](https://updates.cdn-apple.com/private-cloud-compute/c0ecdb4b310cf5239ab2b248dd3098eec297dc5aa3bbe6ada27273262b0b8b64)
is 1,199,454,323 bytes; its SHA-256 is the final URL component. Both
`vphone600ap` identities in BuildManifest.plist select the OS member
`094-39278-029.dmg.aea` (754,974,720 bytes, SHA-256
`963083e36f1064fa5a9fc132d7c57d7306a2f912d3b9d25621c60c78e246af69`).
Unpacking that member with [ipsw v3.1.758](https://github.com/blacktop/ipsw/releases/tag/v3.1.758)
produced the pinned 1,373,634,560-byte APFS volume.

The worker reads the stock driver, Info.plist and CodeResources from that
volume. Only the compiler plugin is taken from the verified
[VPhone 2.17.1 archive](https://github.com/Lakr233/vphone-cli/releases/tag/2.17.1).
The four input hashes in `graphics.json` describe the local staging copy
before signing. Adding the plugin changes the bundle, so the original
CodeResources cannot attest to it. Keep the source and signing output separate.
Do not redistribute the firmware or extracted files with the launcher.

Optionally supply a trusted [rcodesign 0.29.0](https://github.com/indygreg/apple-platform-rs/releases/tag/apple-codesign%2F0.29.0)
executable with `--signer`. The first signing pass changes the plugin while
the legacy resource table still hashes its old bytes. Signing a second copy
rebuilds both tables against the final plugin. The output pins are from the
Linux x86-64 release after independently checking both CodeResources tables,
the driver's Info.plist and resource slots, and all 144 Mach-O code pages.
Different output bytes fail admission. These are reproducible ad-hoc
development signatures, not certificate or device trust checks.

With a signer, `--payload` may name an existing bulk manifest in the output
directory. All old and new sources must match their hashes before publication.
The returned `manifest` is a new file, not a replacement or an install receipt.

Set `SINAPIS_TEST_CLOUDOS_APFS`, `SINAPIS_TEST_VPHONE_ZIP` and
`SINAPIS_TEST_APFS_HELPER` to exercise `TestStageGraphicsRealVolume`.
Set `SINAPIS_TEST_RCODESIGN` as well to exercise signing and readback.

## Staging the guest agent

`ios stage-agent` reads the same pinned VPhone archive as the graphics
worker. The arm64 executable loads `@rpath/libswiftCompatibilitySpan.dylib`;
the payload supplies it under the executable's `/usr/lib/vphone` search path.
Both binaries and the service description retain their exact release bytes.
The worker accepts only the captured 23G90 binary service cache (SHA-256
`12ded958abb69dc40e5c60664d8e2260a6f6214b6a2a52eabc9940f2621f2119`).
It adds one job to a copy, round-trips the complete property list and records
the original digest for installation. Duplicate jobs and conflicting targets
fail before publication. The optional base manifest remains unchanged.

Set `SINAPIS_TEST_GUEST_ORIGINALS` to the captured directory and
`SINAPIS_TEST_VPHONE_ZIP` to the local archive for `TestStageAgentRealInputs`.
The reference cache was independently decoded and compared with the original
690 jobs and all other fields. This checks staging, not the guest's runtime
permissions or its health response.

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
