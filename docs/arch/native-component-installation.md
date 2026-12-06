# Native component installation

`internal/nativecomponents` installs pinned Windows engine and restore packages
and the OpenAVB/OpenSEP boot ROMs. It uses the existing resumable SHA-256 cache;
the caller supplies that cache with the application's network configuration.

Each package is installed under `<root>/<component-id>/<package-key>`. The key
includes the platform, download pins, archive selection and required files. ZIP
build artifacts retain their matching source archives in the download cache; only
the runtime ZIP is unpacked. Runtime DLLs, licenses and provenance are installed
together. ROMs and their notices come from the same fixed vphone-cli commit.

Installation holds a component lock and writes into a temporary directory. File
paths, sizes, platform manifests and required entries are checked before the
directory becomes available. A receipt records every installed file's size and
SHA-256. Reuse checks the whole installation, including unexpected files. A
damaged installation is replaced from verified downloads after the replacement
passes validation. Cancellation or an invalid new package preserves the previous
version. A failed replacement rollback retains recovery files and reports their
location.

The native Windows creation flow installs these packages in the engine step and
saves their paths in the task inputs. The build step also performs this check
when resuming tasks created before automatic component installation. Each task
pins its package plan before downloading, preserving versions across retries.
Complete Windows firmware preparation and guest payload generation still need
their own implementations and verified packages.

## Validation, 2026-12-06

- Component tests, the race detector and `go vet` passed on Linux arm64. Cases
  cover nested ZIPs, DLL repair, cancellation, retries, hash/platform mismatch,
  duplicate and unsafe paths, symlinks and concurrent installation.
- The component test executable cross-compiled for Windows amd64.
- Integration tests verify installed paths and preservation of the component
  plan after an interrupted installation.
- The live download test installed the actual pinned Windows engine artifact
  (380,071,282 bytes), restore artifact (8,209,780 bytes), and both ROMs with their
  notices. SHA-256, extraction, runtime manifests and reuse verification passed.
  The complete live test took 76.90 seconds on this development machine.
- The Windows executables were inspected as package contents; Windows process
  execution and installation through to the iOS first screen remain to be tested.

Current build artifacts are pinned to workflow runs `47599714780` and
`47599714774` through nightly.link. Their GitHub retention is finite; a distributed
installer needs durable release URLs for these exact verified archives.
