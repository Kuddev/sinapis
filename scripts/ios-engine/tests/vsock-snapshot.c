/* SPDX-License-Identifier: GPL-2.0-or-later
 * Linux fixture for vsock-snapshot.sh. Count bytes written on each connection.
 */
#include <assert.h>
#include <endian.h>
#include <linux/virtio_vsock.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef struct SinapisVSock SinapisVSock;
typedef struct { uint8_t status; } VirtIODevice;
typedef struct { unsigned avail, used, notified; bool event; } VirtQueue;
typedef struct { unsigned in_num, out_num; } VirtQueueElement;
typedef enum { CHR_EVENT_CLOSED, CHR_EVENT_OPENED } QEMUChrEvent;
typedef struct { SinapisVSock *owner; } CharBackend;
typedef unsigned QEMUBH, VMChangeStateEntry, RunState, guint;

static bool running;
static struct virtio_vsock_hdr packet;
static unsigned bytes, capacity;

#define VIRTIO_DEVICE(s) ((VirtIODevice *)(s))
#define SINAPIS_VSOCK(s) ((SinapisVSock *)(s))
#define runstate_is_running() running
#define virtio_device_disabled(vdev) false
#define virtio_queue_ready(q) ((q) != NULL)
#define VIRTQUEUE_MAX_SIZE 1024
#define virtio_notify(vdev, q) ((q)->notified++)
#define virtio_error(...) assert(false)
#define cpu_to_le32 htole32
#define le32_to_cpu le32toh
#define le64_to_cpu le64toh
#define iov_from_buf(sg, count, offset, buf, len) (len)
#define iov_size(sg, count) sizeof(packet)
#define iov_to_buf(sg, count, offset, buf, len) memcpy(buf, &packet, len)
#define g_free free
#define g_clear_pointer(p, fn) do { fn(*(p)); *(p) = NULL; } while (0)
#define g_source_remove(tag) ((void)0)
#define qemu_bh_cancel(bh) ((void)0)
#define qemu_bh_schedule(bh) ((void)0)
#define receive_packet(s) ((void)0)
#define qemu_chr_fe_accept_input(chr) ((void)0)
#define qemu_chr_fe_disconnect(be) chr_event((be)->owner, CHR_EVENT_CLOSED)
#define qemu_chr_fe_add_watch(...) 1
#define virtqueue_detach_element(...) assert(false)
#define virtqueue_unpop(q, elem, len) ((q)->avail++)

static void chr_event(void *opaque, QEMUChrEvent event);

static VirtQueueElement *virtqueue_pop(VirtQueue *q, size_t size)
{
    if (!q->avail) {
        return NULL;
    }
    q->avail--;
    VirtQueueElement *elem = calloc(1, size);
    elem->in_num = q->event;
    elem->out_num = !q->event;
    return elem;
}

static void virtqueue_push(VirtQueue *q, VirtQueueElement *elem, unsigned len)
{
    assert(running);
    assert(len == (q->event ? sizeof(struct virtio_vsock_event) : 0));
    q->used++;
}

static int qemu_chr_fe_write(CharBackend *chr, uint8_t *data, size_t len)
{
    unsigned n = len > capacity ? capacity : len;
    capacity -= n;
    bytes += n;
    return n;
}

#include "vsock.inc"

static void round_trip(bool restore, bool early_open, unsigned partial, bool late_event)
{
    VirtQueue tx = { .avail = 2 }, event = { .event = true, .avail = !late_event };
    SinapisVSock s = { .tx = &tx, .event = &event, .guest_cid = 3 };
    s.chr.owner = &s;
    packet = (struct virtio_vsock_hdr) {
        .src_cid = htole64(3), .dst_cid = htole64(2), .dst_port = htole32(1025),
        .type = htole16(VIRTIO_VSOCK_TYPE_STREAM), .op = htole16(VIRTIO_VSOCK_OP_RESPONSE),
    };
    running = true;
    bytes = 0;
    capacity = partial;
    chr_event(&s, CHR_EVENT_OPENED);
    set_status(&s.parent_obj, VIRTIO_CONFIG_S_DRIVER_OK);
    assert(bytes == partial && s.pending && s.watch);

    running = false;
    assert(!vsock_pre_save(&s));
    assert(!s.pending && !s.watch && tx.avail == 2 && !tx.used && !event.used);
    if (restore) {
        set_status(&s.parent_obj, 0);
        reset_device(&s.parent_obj);
        assert(!vsock_pre_load(&s));
        s.parent_obj.status = VIRTIO_CONFIG_S_DRIVER_OK;
        assert(!vsock_post_load(&s, 1));
    }
    bool replaced = restore || partial;
    assert(s.connected != replaced);
    bytes = 0;
    capacity = 1024;
    if (replaced && early_open) {
        chr_event(&s, CHR_EVENT_OPENED);
    }
    assert(!bytes && !tx.used && !event.used);
    running = true;
    vm_changed(&s, true, 0);
    if (replaced && !early_open) {
        chr_event(&s, CHR_EVENT_OPENED);
    }
    assert(bytes == (replaced ? 0 : 2 * sizeof(packet)));
    assert(tx.used == 2 && tx.notified == 1);
    assert(event.used == (replaced && !late_event));

    /* A reply submitted on the new connection must still be sent. */
    tx.avail++;
    handle_queue(&s.parent_obj, &tx);
    assert(bytes == (replaced ? 1 : 3) * sizeof(packet) && tx.used == 3);
    event.avail++;
    handle_queue(&s.parent_obj, &event);
    assert(event.used == replaced && event.notified == replaced);
}

int main(void)
{
    for (int i = 0; i < 16; i++) {
        round_trip(i & 1, i & 2, i & 4, i & 8);
    }
    /* A snapshot taken before DRIVER_OK has no previous session to drain. */
    VirtQueue tx = { 0 }, event = { .event = true };
    SinapisVSock s = { .tx = &tx, .event = &event, .guest_cid = 3 };
    running = false;
    assert(!vsock_post_load(&s, 1));
    chr_event(&s, CHR_EVENT_OPENED);
    running = true;
    vm_changed(&s, true, 0);
    bytes = 0;
    capacity = sizeof(packet);
    tx.avail++;
    set_status(&s.parent_obj, VIRTIO_CONFIG_S_DRIVER_OK);
    assert(bytes == sizeof(packet) && tx.used == 1);
    return 0;
}
