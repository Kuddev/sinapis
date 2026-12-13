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
#ifdef CONFIG_PIXMAN
#include "ui/console.h"
#endif
#include "ui/sinapis_frames.h"
#include <glib/gstdio.h>
#ifdef _WIN32
#include "qemu/main-loop.h"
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
#ifdef _WIN32
/* The native wake handle normally belongs to the QEMU main loop's wait set. */
static HANDLE wake_timer;
static WaitObjectFunc *wake_callback;
static void *wake_opaque;
int qemu_add_wait_object(HANDLE handle, WaitObjectFunc *func, void *opaque)
{
    g_assert_null(wake_timer);
    wake_timer = handle;
    wake_callback = func;
    wake_opaque = opaque;
    return 0;
}
void qemu_del_wait_object(HANDLE handle, WaitObjectFunc *func, void *opaque)
{
    g_assert_true(handle == wake_timer);
    wake_timer = NULL;
}
#endif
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

static void verify_damage(Mapping *m, unsigned x, unsigned y, unsigned width, unsigned height)
{
    unsigned slot = atomic_load(&m->frames->published);
    struct sinapis_dirty_rect r = m->frames->slots[slot].dirty[0];
    g_assert_cmpuint(m->frames->slots[slot].dirty_count, ==, 1);
    g_assert_cmpuint(r.x, ==, x);
    g_assert_cmpuint(r.y, ==, y);
    g_assert_cmpuint(r.width, ==, width);
    g_assert_cmpuint(r.height, ==, height);
}

static void publish(int id, const uint8_t *pixels, unsigned stride, unsigned width, unsigned height)
{
    SinapisFrameWrite *write = sinapis_display_begin(id, width, height);
    sinapis_display_convert(write, pixels, stride);
    sinapis_display_finish(id, write, true);
}

/* Emulate the renderer's pitched readback, including the intermediate buffer
 * on the old path. Only pixel bytes are written; padding is not image data. */
static void readback(int id, const uint8_t *src, size_t pitch, unsigned width,
                     unsigned height, uint8_t *staging)
{
    SinapisFrameWrite *write = sinapis_display_begin(id, width, height);
    size_t stride = width * 4;
    uint8_t *dst = staging ? staging : sinapis_display_readback(write, &stride);
    g_assert_nonnull(dst);
    for (unsigned y = 0; y < height; y++) {
        memcpy(dst + y * stride, src + y * pitch, width * 4);
    }
    sinapis_display_convert(write, dst, stride);
    sinapis_display_finish(id, write, true);
}

/* Independent scalar oracle including partial right/bottom boxes. */
static void verify_pixels(Mapping *m, const uint8_t *src, unsigned stride,
                          unsigned width, unsigned height, unsigned scale)
{
    const uint8_t *out = published(m);
    for (unsigned y = 0; y < height; y += scale) {
        for (unsigned x = 0; x < width; x += scale) {
            unsigned nx = MIN(scale, width - x), ny = MIN(scale, height - y);
            const uint8_t *dst = out + y / scale * m->frames->stride + x / scale * 4;
            for (unsigned c = 0; c < 3; c++) {
                unsigned sum = 0;
                for (unsigned j = 0; j < ny; j++) {
                    for (unsigned i = 0; i < nx; i++) {
                        sum += src[(y + j) * stride + (x + i) * 4 + c];
                    }
                }
                g_assert_cmpuint(dst[c], ==, (sum + nx * ny / 2) / (nx * ny));
            }
            g_assert_cmpuint(dst[3], ==, 255);
        }
    }
}

static void verify_box_edges(void)
{
    unsigned seed = 7;
    for (unsigned scale = 1; scale <= 4; scale *= 2) {
        for (unsigned width = 7; width <= 33; width++) {
            unsigned height = 8 + width % scale, stride = width * 4 + 3;
            size_t len = (height - 1) * stride + width * 4;
            /* Odd address, padded rows, no accessible padding on the last row. */
            uint8_t *pixels = g_new(uint8_t, len + 1) + 1;
            int id = sinapis_display_register(NULL, request);
            sinapis_display_mode(id, width, height);
            Mapping m = create_mapping(DIV_ROUND_UP(width, scale), DIV_ROUND_UP(height, scale));
            Error *err = NULL;
            qmp_x_sinapis_display_bind(id, m.path, 120, scale, &err);
            g_assert_null(err);
            for (unsigned y = 0; y < height; y++) {
                for (unsigned x = 0; x < width; x++) {
                    uint8_t *p = pixels + y * stride + x * 4;
                    seed = seed * 1664525u + 1013904223u;
                    p[0] = seed >> 24;
                    p[1] = 255;
                    p[2] = x % 2;
                    p[3] = seed >> 16;
                }
            }
            now_ns += 10000000;
            publish(id, pixels, stride, width, height);
            verify_pixels(&m, pixels, stride, width, height, scale);
            if (scale == 1) {
                /* The last row ends at the allocation boundary. Exercise
                 * both the SIMD groups and the unaligned RGB tail. */
                unsigned before = frame_events;
                pixels[len - 1] ^= 255;
                now_ns += 10000000;
                publish(id, pixels, stride, width, height);
                g_assert_cmpuint(frame_events, ==, before);
                pixels[len - 2] ^= 1;
                now_ns += 10000000;
                publish(id, pixels, stride, width, height);
                g_assert_cmpuint(frame_events, ==, before + 1);
                verify_damage(&m, width - 1, height - 1, 1, 1);
                verify_pixels(&m, pixels, stride, width, height, scale);
            }
            sinapis_display_unregister(id);
            drop_mapping(&m);
            g_free(pixels - 1);
        }
    }
}

static void verify_direct_readback(void)
{
    enum { WIDTH = 35, HEIGHT = 7, STRIDE = WIDTH * 4 + 3 };
    uint8_t pixels[HEIGHT * STRIDE] = {0};
    int id = sinapis_display_register(NULL, request);
    sinapis_display_mode(id, WIDTH, HEIGHT);
    Mapping m = create_mapping(WIDTH, HEIGHT);
    Error *err = NULL;
    qmp_x_sinapis_display_bind(id, m.path, 120, 1, &err);
    g_assert_null(err);
    now_ns += 10000000;
    readback(id, pixels, STRIDE, WIDTH, HEIGHT, NULL);
    verify_damage(&m, 0, 0, WIDTH, HEIGHT);
    unsigned before = frame_events;
    for (unsigned i = 0; i < WIDTH * 3; i++) {
        pixels[STRIDE + 4 * (i / 3) + i % 3]++;
        pixels[4 * (i / 3) + 3] ^= 255;
        now_ns += 10000000;
        readback(id, pixels, STRIDE, WIDTH, HEIGHT, NULL);
        verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, 1);
        verify_damage(&m, i / 3, 1, 1, 1);
    }
    pixels[3] ^= 255;
    now_ns += 10000000;
    readback(id, pixels, STRIDE, WIDTH, HEIGHT, NULL);
    g_assert_cmpuint(frame_events - before, ==, WIDTH * 3);

    /* Interrupt an overwrite of a previously unchanged row. A later staged
     * conversion must not trust the cached row version in this slot. */
    now_ns += 10000000;
    SinapisFrameWrite *write = sinapis_display_begin(id, WIDTH, HEIGHT);
    size_t stride = 0;
    m.frames->stride = UINT32_MAX;
    m.frames->slot_bytes = UINT64_MAX;
    uint8_t *dst = sinapis_display_readback(write, &stride);
    g_assert_nonnull(dst);
    g_assert_cmpuint(stride, ==, QEMU_ALIGN_UP(WIDTH * 4, 64));
    dst[0] = 99;
    sinapis_display_finish(id, write, false);
    m.frames->stride = stride;
    m.frames->slot_bytes = stride * HEIGHT;
    g_assert_cmpuint(published(&m)[0], ==, 0);
    now_ns += 10000000;
    pixels[STRIDE]++;
    publish(id, pixels, STRIDE, WIDTH, HEIGHT);
    verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, 1);
    verify_damage(&m, 0, 1, 1, 1);

    /* The outer columns change on interior rows, separated by unchanged rows.
     * Alpha at either side is not damage. */
    pixels[STRIDE + 4 * 19]++;
    pixels[2 * STRIDE + 4 * 2]++;
    pixels[4 * STRIDE + 4 * 32]++;
    pixels[6 * STRIDE + 4 * 18]++;
    pixels[3 * STRIDE + 3]++;
    pixels[3 * STRIDE + 4 * (WIDTH - 1) + 3]++;
    now_ns += 10000000;
    readback(id, pixels, STRIDE, WIDTH, HEIGHT, NULL);
    verify_damage(&m, 2, 1, 31, 6);
    verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, 1);

    /* Opaque outer rows, with optional alpha-only changes on either side
     * of a single changed pixel. Neither changes the published rectangle. */
    for (unsigned y = 0; y < HEIGHT; y++) {
        for (unsigned x = 0; x < WIDTH; x++) {
            pixels[y * STRIDE + 4 * x + 3] = 255;
        }
    }
    for (unsigned mask = 0; mask < 4; mask++) {
        pixels[STRIDE + 4 * (WIDTH - 1) + 3] = (mask & 1) ? 0 : 255;
        pixels[5 * STRIDE + 3] = (mask & 2) ? 1 : 255;
        pixels[3 * STRIDE + 4 * 7]++;
        now_ns += 10000000;
        readback(id, pixels, STRIDE, WIDTH, HEIGHT, NULL);
        verify_damage(&m, 7, 3, 1, 1);
        verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, 1);
    }
    g_assert_cmpuint(frame_events - before, ==, WIDTH * 3 + 6);
    before = frame_events;
    now_ns += 10000000;
    write = sinapis_display_begin(id, WIDTH, HEIGHT);
    dst = sinapis_display_readback(write, &stride);
    g_assert_nonnull(dst);
    qmp_x_sinapis_display_unbind(id, &err);
    g_assert_null(err);
    memset(dst, 42, stride * HEIGHT);
    sinapis_display_convert(write, dst, stride);
    sinapis_display_finish(id, write, true);
    g_assert_cmpuint(frame_events, ==, before);
    verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, 1);
    sinapis_display_unregister(id);
    drop_mapping(&m);
}

/* Sparse edits rotate through slots with different row histories. */
static void verify_sparse_updates(void)
{
    enum { WIDTH = 17, HEIGHT = 11, STRIDE = WIDTH * 4 + 3 };
    uint8_t pixels[HEIGHT * STRIDE] = {0};
    const unsigned rows[] = { 0, 8, 5, 1, 10, 3 };
    const unsigned columns[] = { 0, 3, 7, 8, 15, 16 };
    for (unsigned scale = 1; scale <= 4; scale *= 2) {
        int id = sinapis_display_register(NULL, request);
        sinapis_display_mode(id, WIDTH, HEIGHT);
        Mapping m = create_mapping(DIV_ROUND_UP(WIDTH, scale), DIV_ROUND_UP(HEIGHT, scale));
        Error *err = NULL;
        qmp_x_sinapis_display_bind(id, m.path, 120, scale, &err);
        g_assert_null(err);
        if (scale > 1) {
            SinapisFrameWrite *w = sinapis_display_begin(id, WIDTH, HEIGHT);
            size_t stride = STRIDE;
            g_assert_nonnull(w);
            g_assert_null(sinapis_display_readback(w, &stride));
            g_assert_cmpuint(stride, ==, STRIDE);
            sinapis_display_finish(id, w, false);
        }
        now_ns += 10000000;
        publish(id, pixels, STRIDE, WIDTH, HEIGHT);
        for (unsigned i = 0; i < G_N_ELEMENTS(rows); i++) {
            unsigned y = rows[i];
            uint8_t *p = pixels + y * STRIDE + columns[i] * 4;
            p[0] ^= 255;
            p[1] ^= 127;
            now_ns += 10000000;
            publish(id, pixels, STRIDE, WIDTH, HEIGHT);
            verify_damage(&m, columns[i] / scale, y / scale, 1, 1);
            verify_pixels(&m, pixels, STRIDE, WIDTH, HEIGHT, scale);
            unsigned before = frame_events;
            p[3] ^= 255;
            now_ns += 10000000;
            publish(id, pixels, STRIDE, WIDTH, HEIGHT);
            g_assert_cmpuint(frame_events, ==, before);
        }
        sinapis_display_unregister(id);
        drop_mapping(&m);
    }
}

/* Simulate late wakes, one missed tick, and a long suspension. */
static void verify_cadence(void)
{
    const unsigned rates[] = { 30, 60, 120 };
    for (size_t i = 0; i < G_N_ELEMENTS(rates); i++) {
        const int64_t period = 1000000000 / rates[i];
        int id = sinapis_display_register(NULL, request);
        sinapis_display_mode(id, 1, 1);
        Mapping m = create_mapping(1, 1);
        Error *err = NULL;
        qmp_x_sinapis_display_bind(id, m.path, rates[i], 1, &err);
        g_assert_null(err);
        int64_t deadline = now_ns;
        uint8_t pixel[4] = {0};
        for (unsigned tick = 0; tick < 120; tick++) {
            now_ns = deadline + (tick ? 500000 : 0);
            if (tick == 40) {
                now_ns += period;
                deadline += period;
            } else if (tick == 80) {
                now_ns += 3 * period;
                deadline = now_ns;
            }
            pixel[0]++;
            publish(id, pixel, 4, 1, 1);
            deadline += period;
            g_assert_false(sinapis_display_due(id));
            g_assert_nonnull(pending);
            g_assert_true(pending->expire_time == deadline);
        }
        sinapis_display_unregister(id);
        drop_mapping(&m);
    }
}

#ifdef _WIN32
/* Measure wake latency of the Apple-PV sink's actual wait handle. The
 * synthetic guest supplies frames; the Windows kernel schedules the waits. */
static int compare_error(const void *a, const void *b)
{
    int64_t x = *(const int64_t *)a, y = *(const int64_t *)b;
    return (x > y) - (x < y);
}
static void benchmark_deadlines(void)
{
    const unsigned rates[] = { 30, 60, 120 };
    int64_t worst = 0;
    for (size_t i = 0; i < G_N_ELEMENTS(rates); i++) {
        for (unsigned precise = 0; precise <= 1; precise++) {
            Error *err = NULL;
            int id = sinapis_display_register(NULL, request);
            sinapis_display_mode(id, 1, 1);
            Mapping m = create_mapping(1, 1);
            qmp_x_sinapis_display_bind(id, m.path, rates[i], 1, &err);
            g_assert_null(err);
            if (precise) {
                g_assert_nonnull(wake_timer);
            }
            int64_t errors[180];
            now_ns = g_get_monotonic_time() * 1000;
            for (unsigned n = 0; n < G_N_ELEMENTS(errors); n++) {
                uint8_t pixel[4] = { n };
                publish(id, pixel, 4, 1, 1);
                g_assert_false(sinapis_display_due(id));
                g_assert_nonnull(pending);
                now_ns = g_get_monotonic_time() * 1000;
                while (now_ns < pending->expire_time) {
                    if (precise) {
                        g_assert_cmpuint(WaitForSingleObject(wake_timer, 1000), ==, WAIT_OBJECT_0);
                        now_ns = g_get_monotonic_time() * 1000;
                        wake_callback(wake_opaque);
                    } else {
                        Sleep((DWORD)((pending->expire_time - now_ns + 999999) / 1000000));
                        now_ns = g_get_monotonic_time() * 1000;
                    }
                }
                errors[n] = now_ns - pending->expire_time;
            }
            qsort(errors, G_N_ELEMENTS(errors), sizeof(errors[0]), compare_error);
            printf("%u Hz %s wake lateness (ns): p50=%" PRId64 " p99=%" PRId64
                   " max=%" PRId64 "\n", rates[i], precise ? "high-resolution" : "poll timeout",
                   errors[89], errors[178], errors[179]);
            if (precise) {
                worst = MAX(worst, errors[179]);
            }
            sinapis_display_unregister(id);
            drop_mapping(&m);
        }
    }
    g_assert_true(worst <= 500000);
}
#endif

static void benchmark_readback(int id, Mapping *m, uint8_t *src[2], unsigned pitch)
{
    unsigned width = m->frames->width, height = m->frames->height;
    uint8_t *scratch = g_malloc((size_t)width * height * 4);
    for (unsigned moving = 0; moving < 2; moving++) {
        for (unsigned direct = 0; direct < 2; direct++) {
            unsigned before = frame_events;
            gint64 start = g_get_monotonic_time();
            for (unsigned i = 0; i < 60; i++) {
                now_ns += 17000000;
                readback(id, src[moving ? i % 2 : 1], pitch, width, height,
                         direct ? NULL : scratch);
            }
            double ms = (g_get_monotonic_time() - start) / 60000.;
            printf("%ux%u readback=%s %s %.3f ms/frame; %u/60 publications\n",
                   width, height, direct ? "direct" : "staged",
                   moving ? "changing" : "static", ms, frame_events - before);
            g_assert_cmpuint(frame_events - before, ==, moving ? 60 : 0);
            verify_pixels(m, src[1], pitch, width, height, 1);
        }
    }
    g_free(scratch);
}

static void benchmark_local_update(int id, Mapping *m, uint8_t *src, unsigned pitch,
                                   const char *alpha)
{
    unsigned width = m->frames->width, height = m->frames->height;
    unsigned before = frame_events;
    uint64_t bytes = 0;
    gint64 start = g_get_monotonic_time();
    for (unsigned i = 0; i < 60; i++) {
        for (unsigned y = height / 2; y < height / 2 + 32; y++) {
            for (unsigned x = width / 2; x < width / 2 + 32; x++) {
                src[y * pitch + x * 4] ^= 255;
            }
        }
        now_ns += 17000000;
        readback(id, src, pitch, width, height, NULL);
        unsigned slot = atomic_load(&m->frames->published);
        struct sinapis_dirty_rect r = m->frames->slots[slot].dirty[0];
        bytes += (uint64_t)r.width * r.height * 4;
    }
    double ms = (g_get_monotonic_time() - start) / 60000.;
    printf("%ux%u readback=direct 32x32 alpha=%s %.3f ms/frame; %" PRIu64
           " dirty BGRA bytes/frame\n", width, height, alpha, ms, bytes / 60);
    g_assert_cmpuint(frame_events - before, ==, 60);
    verify_pixels(m, src, pitch, width, height, 1);
}

static void benchmark(void)
{
    const unsigned width = 1179, height = 2556, stride = width * 4 + 12;
    const size_t bytes = (size_t)stride * height;
    uint8_t *src[2] = { g_malloc(bytes), g_malloc(bytes) };
    unsigned seed = 1;
    for (size_t i = 0; i < bytes; i++) {
        seed = seed * 1664525u + 1013904223u;
        src[0][i] = seed >> 24;
        src[1][i] = ~src[0][i];
    }
    int id = sinapis_display_register(NULL, request);
    sinapis_display_mode(id, width, height);
    for (unsigned scale = 1; scale <= 4; scale *= 2) {
        Mapping m = create_mapping(DIV_ROUND_UP(width, scale),
                                   DIV_ROUND_UP(height, scale));
        Error *err = NULL;
        qmp_x_sinapis_display_bind(id, m.path, 60, scale, &err);
        g_assert_null(err);
        for (unsigned i = 0; i < 4; i++) {
            now_ns += 17000000;
            publish(id, src[i % 2], stride, width, height);
            verify_pixels(&m, src[i % 2], stride, width, height, scale);
        }
        if (scale == 1) {
            benchmark_readback(id, &m, src, stride);
            benchmark_local_update(id, &m, src[1], stride, "mixed");
            uint8_t *opaque = g_malloc(bytes);
            memcpy(opaque, src[1], bytes);
            for (size_t j = 3; j < bytes; j += 4) {
                opaque[j] = 255;
            }
            benchmark_local_update(id, &m, opaque, stride, "opaque");
            g_free(opaque);
        }
        for (unsigned moving = 0; moving < 2; moving++) {
            unsigned before = frame_events;
            gint64 start = g_get_monotonic_time();
            for (unsigned i = 0; i < 60; i++) {
                now_ns += 17000000;
                publish(id, src[moving ? i % 2 : 1], stride, width, height);
            }
            double ms = (g_get_monotonic_time() - start) / 60000.;
            printf("1179x2556 scale=%u %s %.3f ms/frame %.1f equivalent FPS; %u/60 publications\n",
                   scale, moving ? "changing" : "static", ms, 1000. / ms, frame_events - before);
            g_assert_cmpuint(frame_events - before, ==, moving ? 60 : 0);
            verify_pixels(&m, src[1], stride, width, height, scale);
        }
        qmp_x_sinapis_display_unbind(id, &err);
        g_assert_null(err);
        drop_mapping(&m);
    }
    sinapis_display_unregister(id);
    g_free(src[0]);
    g_free(src[1]);
}

#ifdef CONFIG_PIXMAN
static DisplayChangeListener *listener;
static DisplaySurface scanout;
QemuConsole *qemu_console_lookup_by_index(unsigned int index)
{
    return (QemuConsole *)&scanout;
}
bool qemu_console_is_graphic(QemuConsole *con) { return true; }
DisplaySurface *qemu_console_surface(QemuConsole *con) { return &scanout; }
void register_displaychangelistener(DisplayChangeListener *dcl)
{
    listener = dcl;
    dcl->ops->dpy_gfx_switch(dcl, &scanout);
}

static void verify_desktop(void)
{
    Error *err = NULL;
    g_setenv("SINAPIS_VIRTIO_SCANOUT", "1", TRUE);
    g_setenv("SINAPIS_FRAME_TEXTURES", "2", TRUE);
    scanout.image = pixman_image_create_bits(PIXMAN_x8r8g8b8, 5, 3, NULL, 0);
    pixman_image_get_data(scanout.image)[0] = 0x00123456;
    SinapisDisplayInfo *info = qmp_x_sinapis_display_info(0, &err);
    g_assert_null(err);
    g_assert_cmpuint(info->width, ==, 5);
    g_free(info);
    Mapping a = create_mapping(5, 3);
    qmp_x_sinapis_display_bind(0, a.path, 60, 1, &err);
    g_assert_null(err);
    g_assert_cmpuint(published(&a)[0], ==, 0x56);
    pixman_image_unref(scanout.image);
    scanout.image = pixman_image_create_bits(PIXMAN_x8b8g8r8, 3, 5, NULL, 0);
    pixman_image_get_data(scanout.image)[0] = 0x00563412;
    listener->ops->dpy_gfx_switch(listener, &scanout);
    g_assert_false(sinapis_display_watched(0));
    Mapping b = create_mapping(3, 5);
    qmp_x_sinapis_display_bind(0, b.path, 60, 1, &err);
    g_assert_null(err);
    g_assert_cmpuint(published(&b)[0], ==, 0x56);
    now_ns += 20000000;
    pixman_image_get_data(scanout.image)[0] = 0x00773412;
    listener->ops->dpy_gfx_update(listener, 0, 0, 1, 1);
    g_assert_cmpuint(published(&b)[0], ==, 0x77);
    g_assert_cmpuint(published(&a)[0], ==, 0x56);
    Mapping c = create_mapping(2, 3);
    pixman_image_get_data(scanout.image)[14] = 0x00ff0000;
    qmp_x_sinapis_display_bind(0, c.path, 60, 2, &err);
    g_assert_null(err);
    g_assert_cmpuint(published(&c)[2 * 64 + 4], ==, 255);
    qmp_x_sinapis_display_unbind(0, &err);
    g_assert_null(err);
    drop_mapping(&c);
    sinapis_display_unregister(0);
    pixman_image_unref(scanout.image);
    drop_mapping(&a);
    drop_mapping(&b);
    puts("VirtIO console scanout: BGRA, RGBX, update and mode switch passed");
}
#endif

int main(int argc, char **argv)
{
#ifdef _WIN32
    if (argc == 2 && !strcmp(argv[1], "--timing")) {
        benchmark_deadlines();
        return 0;
    }
#endif
    if (argc == 2 && !strcmp(argv[1], "--bench")) {
        benchmark();
        return 0;
    }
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
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(frame_events, ==, 1);
    g_assert_cmpuint(last_seq, ==, 1);
    g_assert_cmpuint(published(&m)[0], ==, 6); /* box filter */
    g_assert_cmpuint(published(&m)[3], ==, 255);
    g_assert_cmpuint(published(&m)[64 + 8], ==, 24); /* partial edge */
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(frame_events, ==, 1); /* frame-rate cap */
    g_assert_false(sinapis_display_due(id));
    g_assert_nonnull(pending);
    now_ns = pending->expire_time;
    QEMUTimer *timer = pending;
    pending = NULL;
    timer->cb(timer->opaque);
    g_assert_cmpuint(requested, ==, 2);
    pixels[0] += 16;
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 2);
    unsigned slot = atomic_load(&m.frames->published);
    g_assert_cmpuint(m.frames->slots[slot].dirty[0].height, ==, 1);
    for (unsigned i = 0; i < 3; i++) {
        atomic_store(&m.frames->slots[i].state, 1);
    }
    now_ns += 10000000;
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 2); /* no pinned slot is overwritten */
    g_assert_false(sinapis_display_due(id));
    for (unsigned i = 0; i < 3; i++) {
        atomic_store(&m.frames->slots[i].state, 0);
    }
    /* A mutable shared header must not enlarge or redirect the write. */
    m.frames->width = m.frames->height = m.frames->stride = UINT32_MAX;
    m.frames->slot_bytes = UINT64_MAX;
    pixels[0] -= 16;
    now_ns += 10000000;
    publish(id, pixels, 20, 5, 3);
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
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 3);
    atomic_store(&m.frames->subscribers, 1);
    sinapis_display_invalidate(id);
    publish(id, pixels, 20, 5, 3);
    g_assert_cmpuint(last_seq, ==, 4);
    verify_damage(&m, 0, 0, 3, 2);
    now_ns += 10000000;
    SinapisFrameWrite *stale = sinapis_display_begin(id, 5, 3);
    g_assert_nonnull(stale);
    sinapis_display_mode(id, 3, 5);
    sinapis_display_convert(stale, pixels, 20);
    sinapis_display_finish(id, stale, true);
    g_assert_cmpuint(frame_events, ==, 4);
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
    verify_direct_readback();
    verify_box_edges();
    verify_sparse_updates();
    verify_cadence();
#ifdef CONFIG_PIXMAN
    verify_desktop();
#endif
    puts("Native frame publisher: mapping, scale, alpha, leases, 30/60/120 Hz phase, idle and mode tests passed");
    return 0;
}
