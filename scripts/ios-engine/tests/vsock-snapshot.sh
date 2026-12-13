#!/bin/sh
# Compile the actual device callbacks with a split queue and a backpressured chardev.
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sed -n -e '/^#define PACKET_BYTES/,/^#define QUEUE_SIZE/p' \
       -e '/^struct SinapisVSock {/,/^};/p' \
       -e '/^static bool driver_running(/,/^static void receive_packet(/{ /^static void receive_packet(/!p; }' \
       -e '/^static void transmit(void \*opaque)$/,/^static void get_config(/{ /^static void get_config(/!p; }' \
       -e '/^static int vsock_pre_save(/,/^static const VMStateDescription vmstate =/{ /^static const VMStateDescription/!p; }' \
       ../../../engine/qemu/hw/virtio/virtio-sinapis-vsock.c > "$tmp/vsock.inc"
"${CC:-cc}" -std=gnu11 -Wall -Werror -I"$tmp" vsock-snapshot.c -o "$tmp/vsock"
"$tmp/vsock"
