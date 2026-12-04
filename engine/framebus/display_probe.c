/* SPDX-License-Identifier: Apache-2.0
 * Synthetic native-publisher regression tests. Uses real shared mappings and
 * the production publisher, with a deterministic clock and captured QMP events.
 */
#include "qemu/osdep.h"
#include "qemu/timer.h"
#include "qapi/error.h"
#include "qapi/qapi-commands-ui.h"
#include "qapi/qapi-events-ui.h"
#include "ui/sinapis-display.h"
#include "ui/sinapis_frames.h"
#include <glib/gstdio.h>
#ifdef _WIN32
#include <windows.h>
#include <io.h>
#else
#include <sys/mman.h>
#endif

static int64_t now_ns = 1000000000;
static unsigned requested, frame_events, mode_events;
static QEMUTimer *pending;
static uint64_t last_seq;

/* Only clock/scheduler and QMP notification side effects are substituted. */
int64_t qemu_clock_get_ns(QEMUClockType type) { return now_ns; }
void timer_init_full(QEMUTimer *t, QEMUTimerListGroup *group,
                     QEMUClockType type, int scale, int attributes,
                     QEMUTimerCB *cb, void *opaque)
{
    t->cb = cb;
    t->opaque = opaque;
}
void timer_del(QEMUTimer *t) { if (pending == t) { pending = NULL; } }
void timer_mod(QEMUTimer *t, int64_t when)
{
    g_assert_cmpint(when, >, now_ns);
    t->expire_time = when;
    pending = t;
}
void qapi_event_send_sinapis_frame(uint32_t display, uint64_t seq, uint64_t timestamp)
{
    g_assert_cmpuint(display, ==, 0);
    g_assert_cmpuint(timestamp, ==, now_ns);
    frame_events++;
    last_seq = seq;
}
void qapi_event_send_sinapis_display_mode(uint32_t display, uint32_t width, uint32_t height)
{
    mode_events++;
}
void error_setg_internal(Error **errp, const char *file, int line,
                         const char *func, const char *fmt, ...)
{
    va_list ap;
    va_start(ap, fmt);
    g_assert_nonnull(errp);
    g_assert_null(*errp);
    *errp = (Error *)g_strdup_vprintf(fmt, ap);
    va_end(ap);
}
int qemu_open(const char *name, int flags, Error **errp)
{
    int fd = open(name, flags, 0600);
    if (fd < 0) {
        error_setg(errp, "open failed");
    }
    return fd;
}
static void request(void *opaque) { requested++; }
static void clear_error(Error **errp)
{
    g_assert_nonnull(*errp);
    g_free(*errp);
    *errp = NULL;
}

typedef struct Mapping {
    char *path;
    struct sinapis_frames *frames;
    size_t bytes;
} Mapping;
static Mapping create_mapping(unsigned width, unsigned height)
{
    Mapping m = {0};
    unsigned stride = (width * 4 + 63) & ~63u;
    m.bytes = SINAPIS_FRAME_HEADER_BYTES + 3 * (size_t)stride * height;
    int fd = g_file_open_tmp("sinapis-display-test-XXXXXX", &m.path, NULL);
    g_assert_cmpint(fd, >=, 0);
#ifdef _WIN32
    g_assert_cmpint(_chsize_s(fd, m.bytes), ==, 0);
    HANDLE section = CreateFileMappingW((HANDLE)_get_osfhandle(fd), NULL,
                                        PAGE_READWRITE, 0, 0, NULL);
    g_assert_nonnull(section);
    m.frames = MapViewOfFile(section, FILE_MAP_READ | FILE_MAP_WRITE, 0, 0, m.bytes);
    CloseHandle(section);
#else
    g_assert_cmpint(ftruncate(fd, m.bytes), ==, 0);
    m.frames = mmap(NULL, m.bytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    g_assert_true(m.frames != MAP_FAILED);
#endif
    /* GLib created a file descriptor, not a QEMU socket descriptor. */
    g_assert_true(g_close(fd, NULL));
    g_assert_nonnull(m.frames);
    memset(m.frames, 0, m.bytes);
    *m.frames = (struct sinapis_frames) {
        .magic = SINAPIS_FRAME_MAGIC, .version = SINAPIS_FRAME_VERSION,
        .header_bytes = SINAPIS_FRAME_HEADER_BYTES, .width = width,
        .height = height, .stride = stride, .format = SINAPIS_FRAME_BGRA8,
        .slot_bytes = (size_t)stride * height,
    };
    atomic_store(&m.frames->subscribers, 1);
    return m;
}
static void drop_mapping(Mapping *m)
{
#ifdef _WIN32
    UnmapViewOfFile(m->frames);
#else
    munmap(m->frames, m->bytes);
#endif
    g_assert_cmpint(unlink(m->path), ==, 0);
    g_free(m->path);
}
static uint8_t *published(Mapping *m)
{
    return sinapis_frame_pixels(m->frames, atomic_load(&m->frames->published));
}

int main(void)
{
    Error *err = NULL;
    g_assert_null(qmp_x_sinapis_display_info(0, &err));
    clear_error(&err);
    int id = sinapis_display_register(NULL, request);
    g_assert_cmpint(id, ==, 0);
    sinapis_display_mode(id, 5, 3);
    sinapis_display_mode(id, 5, 3);
    g_assert_cmpuint(mode_events, ==, 1);
    SinapisDisplayInfo *info = qmp_x_sinapis_display_info(id, &err);
    g_assert_null(err);
    g_assert_cmpuint(info->width, ==, 5);
    g_assert_cmpuint(info->height, ==, 3);
    g_free(info);
    Mapping m = create_mapping(3, 2);
    qmp_x_sinapis_display_bind(id, m.path, 0, 2, &err);
    clear_error(&err);
    qmp_x_sinapis_display_bind(id, m.path, 120, 3, &err);
    clear_error(&err);
    qmp_x_sinapis_display_bind(id, "relative", 120, 2, &err);
    clear_error(&err);
    qmp_x_sinapis_display_bind(id, m.path, 120, 1, &err);
    clear_error(&err);
    m.frames->magic = 0;
    qmp_x_sinapis_display_bind(id, m.path, 120, 2, &err);
    clear_error(&err);
    m.frames->magic = SINAPIS_FRAME_MAGIC;
    qmp_x_sinapis_display_bind(id, m.path, 120, 2, &err);
    g_assert_null(err);
    g_assert_cmpuint(requested, ==, 1);
    g_assert_true(sinapis_display_due(id));
    uint8_t pixels[5 * 3 * 4];
    for (unsigned y = 0; y < 3; y++) {
        for (unsigned x = 0; x < 5; x++) {
            memset(pixels + (y * 5 + x) * 4, y * 10 + x, 4);
        }
    }
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(frame_events, ==, 1);
    g_assert_cmpuint(last_seq, ==, 1);
    g_assert_cmpuint(published(&m)[0], ==, 6); /* box filter */
    g_assert_cmpuint(published(&m)[3], ==, 255);
    g_assert_cmpuint(published(&m)[64 + 8], ==, 24); /* partial edge */
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(frame_events, ==, 1); /* frame-rate cap */
    g_assert_false(sinapis_display_due(id));
    g_assert_nonnull(pending);
    now_ns = pending->expire_time;
    QEMUTimer *timer = pending;
    pending = NULL;
    timer->cb(timer->opaque);
    g_assert_cmpuint(requested, ==, 2);
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 2);
    for (unsigned i = 0; i < 3; i++) {
        atomic_store(&m.frames->slots[i].state, 1);
    }
    now_ns += 10000000;
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 2); /* no pinned slot is overwritten */
    g_assert_false(sinapis_display_due(id));
    for (unsigned i = 0; i < 3; i++) {
        atomic_store(&m.frames->slots[i].state, 0);
    }
    /* A mutable shared header must not enlarge or redirect the write. */
    m.frames->width = m.frames->height = m.frames->stride = UINT32_MAX;
    m.frames->slot_bytes = UINT64_MAX;
    now_ns += 10000000;
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 3);
    g_assert_null(pending);
    m.frames->width = 3;
    m.frames->height = 2;
    m.frames->stride = 64;
    m.frames->slot_bytes = 128;
    atomic_store(&m.frames->subscribers, 0);
    now_ns += 10000000;
    g_assert_false(sinapis_display_watched(id));
    g_assert_false(sinapis_display_due(id));
    sinapis_display_publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 3);
    sinapis_display_mode(id, 3, 5);
    g_assert_cmpuint(mode_events, ==, 2);
    g_assert_false(sinapis_display_watched(id));
    g_assert_cmpuint(published(&m)[0], ==, 6); /* detached leases survive */
    qmp_x_sinapis_display_unbind(id, &err);
    g_assert_null(err);
    sinapis_display_unregister(id);
    sinapis_display_unregister(id);
    for (int i = 0; i < 16; i++) {
        g_assert_cmpint(sinapis_display_register(NULL, request), ==, i);
    }
    g_assert_cmpint(sinapis_display_register(NULL, request), ==, -1);
    for (int i = 0; i < 16; i++) {
        sinapis_display_unregister(i);
    }
    drop_mapping(&m);
    puts("Native frame publisher: mapping, scale, alpha, leases, FPS, idle and mode tests passed");
    return 0;
}
