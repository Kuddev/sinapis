# Native firmware helper

`sinapis-firmware` retains the pinned vphone-cli firmware patch catalogue and
vphone-linux portability shims in a separate native process. Go owns downloads,
VM lifetime, progress, cancellation, restore transport and installation.

The current build checks the Linux executable and CLI validation. It does not
download or package Apple firmware. Windows host adaptation and real firmware
restore are pending. The original project licenses and attribution remain in the
staged source trees; do not publish a binary without its required source and notices.

Build on Linux with Swift 6.4.1 and the dependencies from the dedicated workflow:

```sh
SINAPIS_FIRMWARE_BUILD=/absolute/build/path bash engine/firmware/build-linux.sh
```
