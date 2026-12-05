# Native recovery transport

`sinapis_vusb` connects directly to one QEMU `vresearch-vusb` chardev on numeric
IPv4 loopback. It performs control, bulk, reset and string-descriptor transfers
with bounded frames and deadlines. The process owns the socket; the C API is
serialized by its caller. It does not install USB/IP or access a host USB driver.

The libirecovery overlay is applied only to the reviewed vphone-cli source with
SHA-256 `f84bb59f027f891cd6a29af302cddb1893799f45791982cd2554363c077694e7`.
It adds a virtual path when `SINAPIS_VUSB_ENDPOINT=127.0.0.1:PORT` is set:

- `irecv_open_with_ecid` requires a nonzero expected ECID and checks the guest's
  descriptor and serial before returning the client.
- control, bulk, reset, configuration and alternate-interface calls use the
  chardev. Claiming default interface 0 requires no guest control request,
  matching upstream's host-only claim and iBSS's supported USB requests.
- device-event subscriptions require `SINAPIS_VUSB_ECID` as hexadecimal and poll
  only the selected socket while it has no active transfer owner. They emit
  actual add/remove/mode changes and never enumerate physical devices.
  A mode change reports removal first and verifies the new mode on the next
  probe before reporting addition, so the restore worker can observe both states.
- without the endpoint variable the original physical USB implementation remains.

QEMU arguments are separate argv values:

```text
-chardev socket,id=vusb,host=127.0.0.1,port=PORT,server=on,wait=off
-global vresearch-vusb.chardev=vusb
```

The engine manager must reserve the endpoint for the selected VM and keep it
local. The raw transport is a trusted local process boundary, not an authenticated
network service.

## Build and test

Stage source into a directory outside the checkout; each file is pinned by URL
and SHA-256 in `sources.json`. This includes upstream license texts. The script
fetches source only, not firmware or prebuilt runtime assets.

```sh
python3 engine/restore/stage_sources.py /tmp/sinapis-restore-sources
cmake -S engine/restore -B /tmp/sinapis-restore-build \
  -DCMAKE_BUILD_TYPE=Release \
  -DSINAPIS_RESTORE_SOURCES=/tmp/sinapis-restore-sources
cmake --build /tmp/sinapis-restore-build --parallel 2
python3 engine/restore/test_probe.py /tmp/sinapis-restore-build
```

Linux needs the libusb development package. Windows uses MSYS2 clang64 CMake,
Ninja and Python; the socket library links WinSock, and upstream's retained
physical branch links SetupAPI. Go does not link any of these C objects.

- `sinapis-restore probe 127.0.0.1:PORT EXPECTED_ECID_HEX`: direct protocol probe.
- `sinapis-irecovery-probe 127.0.0.1:PORT EXPECTED_ECID_HEX`: uses the overlaid
  upstream libirecovery client, including nonce/configuration handling.
- `sinapis-irecovery-probe --events ...`: verifies virtual device notifications.

The Python test runs both compiled programs against an in-memory USB descriptor
server. Its twelve cases validate the native transport and source overlay, not
an actual iOS restore. A full restore still needs the RestoreOS usbmux stream,
TSS tickets, prepared firmware and guest component installation.

TSS HTTPS uses the Apple Root CA published by Apple's certificate authority,
whose DER SHA-256 and official download URL are fixed in `tss-trust.json`.
The dependency builder validates and embeds that root in libtatsu for ticket
requests. Peer and hostname checks remain enabled; the host trust store is
unchanged. Certificate and TSS server errors are visible without debug logging.
Ticket responses are parsed only after a complete, successful HTTP transfer;
truncated bodies and HTTP errors fail even if the body contains a success marker.

Device-event waits use vphone-linux's TCG multiplier of 10. For example, iBSS
reconnection waits up to 100 seconds. `VPHONE_RESTORE_TIMEOUT_SCALE` accepts an
integer from 1 to 100; invalid values retain 10. The owning Go task's cancellation
and total deadline also stop the restore process.

## Source and licenses

This adapter is LGPL-2.1-or-later. `sources.json` pins the original libirecovery
source, header and COPYING from `Lakr233/vphone-cli@36bb0e5`, and the collection /
thread helper sources from `libimobiledevice-glue@864943c7`. Original copyright
headers remain in the generated source. The VUSB wire format follows
`YahiaAngelo/vphone-linux@5c4e0ec` (`tools/vusb-usbip.py`, MIT), whose notice is
included in `NOTICE`.

Distributing a helper build includes this overlay, the matching staged sources,
license files and build instructions. Renaming the helper does not remove those
requirements or attribute upstream code to Sinapis.

## Standalone restore core

Build the pinned dependencies into an isolated prefix, then enable the full
restore core. Go invokes the resulting executable as a separate process.

```sh
python3 engine/restore/build_dependencies.py /tmp/sinapis-restore-deps /tmp/sinapis-restore-prefix
PKG_CONFIG_PATH=/tmp/sinapis-restore-prefix/lib/pkgconfig cmake -S engine/restore \
  -B /tmp/sinapis-restore-full-build -DSINAPIS_FULL_RESTORE=ON \
  -DSINAPIS_RESTORE_SOURCES=/tmp/sinapis-restore-sources \
  -DCMAKE_PREFIX_PATH=/tmp/sinapis-restore-prefix
cmake --build /tmp/sinapis-restore-full-build --parallel 2
python3 engine/restore/test_core.py /tmp/sinapis-restore-full-build/sinapis-restore-core
python3 engine/restore/test_components.py /tmp/sinapis-restore-full-build/sinapis-restore-components-probe
```

The source overlay replaces Darwin FILE stream swapping and nanosecond clock
calls with process output capture and a portable monotonic clock. It retains the
upstream restore implementation, Apple ticket handling and component ordering.
RestoreOS traffic uses the selected VM's loopback usbmux listener; recovery mode
uses its virtual-USB socket. Both addresses and the expected ECID are explicit.

`--boot-ramdisk` accepts a prepared recovery tree without its system OS image;
every other manifest component is still required. Full restore and ticket
operations keep their complete-source checks. The boot path does not extract
the system image from a compressed IPSW.

Linux arm64 compilation and linking passed on 2026-12-04. The three argument /
missing-source cases and seven synthetic virtual-USB probe cases passed. This
build has not yet restored an iOS guest or passed the Windows native runner.
