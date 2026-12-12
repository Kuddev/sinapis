/* SPDX-License-Identifier: Apache-2.0
 * Event-driven Apple-PV readback into the versioned Sinapis frame bus.
 * GPU readback and pixel conversion run together on the render worker.
 */
#include "qemu/osdep.h"
#include "qemu/error-report.h"
#include "qemu/timer.h"
#include "qapi/error.h"
#include "qapi/qapi-commands-ui.h"
#include "qapi/qapi-events-ui.h"
#include "ui/sinapis-display.h"
#include "ui/sinapis_frames.h"
#include "sinapis-pixels.h"
#ifdef _WIN32
#include "qemu/main-loop.h"
#include <io.h>
#include <windows.h>
#ifndef CREATE_WAITABLE_TIMER_HIGH_RESOLUTION
#define CREATE_WAITABLE_TIMER_HIGH_RESOLUTION 0x2
#endif
#else
#include <sys/mman.h>
#endif

#define DISPLAY_LIMIT 16
typedef struct SinapisDisplay {
    void *opaque;
    SinapisDisplayRequest request;
    QEMUTimer *timer;
#ifdef _WIN32
    HANDLE wake_timer;
    int64_t armed_ns;
#endif
    uint32_t width, height, fps;
    int64_t next_ns;
    SinapisFrameWrite *binding;
} SinapisDisplay;
/* At most one AppleGFX render per binding. Unbind drops the owner reference;
 * a pending job retains the mapped file until its completion BH. Both
 * references and the pending slot are managed on the main loop. */
struct SinapisFrameWrite {
    struct sinapis_frames *frames;
    size_t bytes, slot_bytes;
    uint32_t width, height, scale, out_width, out_height, stride;
    int refs, slot, previous;
    unsigned first, end;
    uint64_t generation;
    uint64_t *row_versions;
    uint8_t *scratch;
};

static SinapisDisplay displays[DISPLAY_LIMIT];

static SinapisDisplay *selected(uint32_t id, Error **errp)
{
    if (id >= DISPLAY_LIMIT || !displays[id].request) {
        error_setg(errp, "Sinapis display %u is unavailable", id);
        return NULL;
    }
    return &displays[id];
}

static void request_frame(void *opaque)
{
    SinapisDisplay *d = opaque;
    if (d->binding && d->request &&
        atomic_load_explicit(&d->binding->frames->subscribers, memory_order_acquire)) {
        d->request(d->opaque);
    }
}

static void binding_unref(SinapisFrameWrite *w)
{
    if (w && --w->refs == 0) {
#ifdef _WIN32
        UnmapViewOfFile(w->frames);
#else
        munmap(w->frames, w->bytes);
#endif
        g_free(w->row_versions);
        g_free(w->scratch);
        g_free(w);
    }
}

#ifdef _WIN32
static void wake_main_loop(void *opaque)
{
    SinapisDisplay *d = opaque;
    d->armed_ns = 0;
    /* QEMU dispatches its normal timer after the wait. If the clocks disagree
     * slightly, re-arm for the remaining fraction of the display period. */
    int64_t now = qemu_clock_get_ns(QEMU_CLOCK_REALTIME);
    if (d->binding && now < d->next_ns) {
        sinapis_display_due(d - displays);
    }
}
#endif

static void unbind(SinapisDisplay *d)
{
    if (d->timer) {
        timer_del(d->timer);
    }
#ifdef _WIN32
    if (d->wake_timer) {
        qemu_del_wait_object(d->wake_timer, wake_main_loop, d);
        CloseHandle(d->wake_timer);
        d->wake_timer = NULL;
        d->armed_ns = 0;
    }
#endif
    binding_unref(d->binding);
    d->binding = NULL;
    d->next_ns = 0;
}

int sinapis_display_register(void *opaque, SinapisDisplayRequest request)
{
    for (int id = 0; id < DISPLAY_LIMIT; id++) {
        SinapisDisplay *d = &displays[id];
        if (!d->request) {
            d->opaque = opaque;
            d->request = request;
            d->timer = timer_new_ns(QEMU_CLOCK_REALTIME, request_frame, d);
            return id;
        }
    }
    return -1;
}

void sinapis_display_unregister(int id)
{
    if (id < 0 || id >= DISPLAY_LIMIT) {
        return;
    }
    SinapisDisplay *d = &displays[id];
    if (!d->request) {
        return;
    }
    unbind(d);
    timer_free(d->timer);
    memset(d, 0, sizeof(*d));
}

void sinapis_display_mode(int id, uint32_t width, uint32_t height)
{
    if (id < 0 || id >= DISPLAY_LIMIT) {
        return;
    }
    SinapisDisplay *d = &displays[id];
    if (!d->request) {
        return;
    }
    if (d->width == width && d->height == height) {
        return;
    }
    unbind(d);
    d->width = width;
    d->height = height;
    qapi_event_send_sinapis_display_mode(id, width, height);
}

void sinapis_display_invalidate(int id)
{
    if (id < 0 || id >= DISPLAY_LIMIT || !displays[id].binding) {
        return;
    }
    SinapisDisplay *display = &displays[id];
    assert(display->binding->slot < 0);
    display->binding->previous = -1;
    display->next_ns = 0;
    timer_del(display->timer);
}

bool sinapis_display_watched(int id)
{
    return id >= 0 && id < DISPLAY_LIMIT && displays[id].binding != NULL &&
           atomic_load_explicit(&displays[id].binding->frames->subscribers, memory_order_acquire);
}

bool sinapis_display_due(int id)
{
    if (!sinapis_display_watched(id)) {
        return false;
    }
    SinapisDisplay *d = &displays[id];
    int64_t now = qemu_clock_get_ns(QEMU_CLOCK_REALTIME);
    if (now < d->next_ns) {
        timer_mod(d->timer, d->next_ns);
#ifdef _WIN32
        /* The native handle wakes g_poll on the same queue as input and QMP.
         * The regular QEMU timer owns dispatch and remains the fallback. */
        if (d->wake_timer && d->armed_ns != d->next_ns) {
            LARGE_INTEGER due;
            due.QuadPart = -((d->next_ns - now + 99) / 100);
            if (SetWaitableTimerEx(d->wake_timer, &due, 0, NULL, NULL, NULL, 0)) {
                d->armed_ns = d->next_ns;
            }
        }
#endif
        return false;
    }
    return true;
}

SinapisFrameWrite *sinapis_display_begin(int id, uint32_t width, uint32_t height)
{
    if (!sinapis_display_watched(id)) {
        return NULL;
    }
    SinapisDisplay *d = &displays[id];
    SinapisFrameWrite *w = d->binding;
    int64_t now = qemu_clock_get_ns(QEMU_CLOCK_REALTIME);
    if (w->slot >= 0 || width != w->width || height != w->height || now < d->next_ns) {
        return NULL;
    }
    int64_t period = 1000000000 / d->fps;
    /* Retain phase across late callbacks, skip missed ticks, and re-anchor
     * after a long stall. Never issue a burst of catch-up requests. */
    if (!d->next_ns || now - d->next_ns > 2 * period) {
        d->next_ns = now + period;
    } else {
        d->next_ns += ((now - d->next_ns) / period + 1) * period;
    }
    timer_del(d->timer);
    w->slot = sinapis_frame_begin(w->frames);
    if (w->slot < 0) {
        return NULL;
    }
    w->refs++;
    w->generation++;
    w->first = w->out_height;
    w->end = 0;
    return w;
}

static uint8_t *slot_pixels(SinapisFrameWrite *w, int slot)
{
    /* Only the bind-time validated layout may address the mapping. */
    return (uint8_t *)w->frames + SINAPIS_FRAME_HEADER_BYTES + slot * w->slot_bytes;
}

void sinapis_display_convert(SinapisFrameWrite *w, const uint8_t *pixels, size_t stride)
{
    if (!w || !pixels || stride < (size_t)w->width * 4) {
        return;
    }
    uint8_t *out = slot_pixels(w, w->slot);
    uint8_t *previous = w->previous >= 0 ? slot_pixels(w, w->previous) : NULL;
    uint64_t *versions = w->row_versions + w->slot * w->out_height;
    size_t row_bytes = w->out_width * 4;
    for (unsigned y = 0; y < w->out_height; y++) {
        const uint8_t *row = pixels + (size_t)y * w->scale * stride;
        uint8_t *dst = out + (size_t)y * w->stride;
        const uint8_t *last = previous ? previous + (size_t)y * w->stride : NULL;
        bool same;
        if (w->scale == 1) {
            same = last && same_rgb(row, last, w->width);
            if (!same) {
                opaque_row(dst, row, w->width);
            }
        } else {
            unsigned ny = MIN(w->scale, w->height - y * w->scale);
            box_row(w->scratch, row, stride, w->width, ny, w->scale);
            same = last && !memcmp(w->scratch, last, row_bytes);
            if (!same) {
                memcpy(dst, w->scratch, row_bytes);
            }
        }
        if (same) {
            uint64_t version = w->row_versions[w->previous * w->out_height + y];
            if (versions[y] != version) {
                memcpy(dst, last, row_bytes);
                versions[y] = version;
            }
        } else {
            versions[y] = w->generation;
            w->first = MIN(w->first, y);
            w->end = y + 1;
        }
    }
}

void sinapis_display_finish(int id, SinapisFrameWrite *w, bool present)
{
    if (!w) {
        return;
    }
    struct sinapis_frames *f = w->frames;
    int slot = w->slot;
    if (present && sinapis_display_watched(id) && displays[id].binding == w && w->end) {
        uint64_t now = qemu_clock_get_ns(QEMU_CLOCK_REALTIME);
        f->slots[slot].dirty_count = 1;
        f->slots[slot].dirty[0] = (struct sinapis_dirty_rect){
            0, w->first, w->out_width, w->end - w->first
        };
        sinapis_frame_commit(f, slot, now);
        w->previous = slot;
        qapi_event_send_sinapis_frame(id, atomic_load_explicit(&f->seq, memory_order_acquire), now);
    } else {
        /* Conversion may have replaced an older, now unleased sequence. */
        f->slots[slot].seq = 0;
        atomic_store_explicit(&f->slots[slot].state, 0, memory_order_release);
    }
    w->slot = -1;
    binding_unref(w);
}

SinapisDisplayInfo *qmp_x_sinapis_display_info(uint32_t display, Error **errp)
{
    SinapisDisplay *d = selected(display, errp);
    if (!d) {
        return NULL;
    }
    SinapisDisplayInfo *info = g_new0(SinapisDisplayInfo, 1);
    info->width = d->width;
    info->height = d->height;
    return info;
}

void qmp_x_sinapis_display_unbind(uint32_t display, Error **errp)
{
    SinapisDisplay *d = selected(display, errp);
    if (d) {
        unbind(d);
    }
}

void qmp_x_sinapis_display_bind(uint32_t display, const char *path,
                              uint32_t fps, uint32_t scale, Error **errp)
{
    SinapisDisplay *d = selected(display, errp);
    if (!d) {
        return;
    }
    if (!g_path_is_absolute(path) || !fps || fps > 240 ||
        (scale != 1 && scale != 2 && scale != 4) ||
        !d->width || !d->height || d->width > 8192 || d->height > 8192) {
        error_setg(errp, "Invalid Sinapis display mode, FPS or scale");
        return;
    }
    uint32_t width = (d->width + scale - 1) / scale;
    uint32_t height = (d->height + scale - 1) / scale;
    uint32_t stride = (width * 4 + 63) & ~63u;
    size_t bytes = SINAPIS_FRAME_HEADER_BYTES + 3 * (size_t)stride * height;
    struct sinapis_frames *frames;
#ifdef _WIN32
    g_autofree gunichar2 *wide = g_utf8_to_utf16(path, -1, NULL, NULL, NULL);
    HANDLE file = wide ? CreateFileW((LPCWSTR)wide, GENERIC_READ | GENERIC_WRITE,
                                    FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE,
                                    NULL, OPEN_EXISTING, FILE_FLAG_OPEN_REPARSE_POINT, NULL)
                       : INVALID_HANDLE_VALUE;
    if (file == INVALID_HANDLE_VALUE) {
        error_setg(errp, "Could not open Sinapis frame file");
        return;
    }
    BY_HANDLE_FILE_INFORMATION info;
    LARGE_INTEGER size;
    if (GetFileType(file) != FILE_TYPE_DISK ||
        !GetFileInformationByHandle(file, &info) ||
        (info.dwFileAttributes & (FILE_ATTRIBUTE_DIRECTORY | FILE_ATTRIBUTE_REPARSE_POINT)) ||
        !GetFileSizeEx(file, &size) || size.QuadPart != bytes) {
        CloseHandle(file);
        error_setg(errp, "Invalid Sinapis frame mapping size or file type");
        return;
    }
    HANDLE mapping = CreateFileMappingW(file, NULL, PAGE_READWRITE, 0, 0, NULL);
    frames = mapping ? MapViewOfFile(mapping, FILE_MAP_READ | FILE_MAP_WRITE, 0, 0, bytes) : NULL;
    if (mapping) {
        CloseHandle(mapping);
    }
    CloseHandle(file);
#else
    int fd = qemu_open(path, O_RDWR | O_BINARY | O_NOFOLLOW | O_NONBLOCK, errp);
    if (fd < 0) {
        return;
    }
    struct stat st;
    if (fstat(fd, &st) || !S_ISREG(st.st_mode) || st.st_size != bytes) {
        error_setg(errp, "Invalid Sinapis frame mapping size or file type");
        close(fd);
        return;
    }
    frames = mmap(NULL, bytes, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    if (frames == MAP_FAILED) {
        frames = NULL;
    }
    close(fd);
#endif
    if (!frames) {
        error_setg(errp, "Could not map Sinapis frame file");
        return;
    }
    if (frames->magic != SINAPIS_FRAME_MAGIC || frames->version != SINAPIS_FRAME_VERSION ||
        frames->header_bytes != SINAPIS_FRAME_HEADER_BYTES || frames->format != SINAPIS_FRAME_BGRA8 ||
        frames->width != width || frames->height != height || frames->stride != stride ||
        frames->slot_bytes != (uint64_t)stride * height) {
#ifdef _WIN32
        UnmapViewOfFile(frames);
#else
        munmap(frames, bytes);
#endif
        error_setg(errp, "Sinapis frame header does not match the display");
        return;
    }
    unbind(d);
    SinapisFrameWrite *w = g_new0(SinapisFrameWrite, 1);
    w->refs = 1;
    w->frames = frames;
    w->bytes = bytes;
    w->width = d->width;
    w->height = d->height;
    w->out_width = width;
    w->out_height = height;
    w->scale = scale;
    w->stride = stride;
    w->slot_bytes = (size_t)stride * height;
    w->slot = w->previous = -1;
    w->row_versions = g_new0(uint64_t, SINAPIS_FRAME_SLOTS * height);
    w->scratch = scale > 1 ? g_malloc(width * 4) : NULL;
    d->fps = fps;
    d->binding = w;
#ifdef _WIN32
    d->wake_timer = CreateWaitableTimerExW(NULL, NULL, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION,
                                           TIMER_MODIFY_STATE | SYNCHRONIZE);
    if (d->wake_timer && qemu_add_wait_object(d->wake_timer, wake_main_loop, d) < 0) {
        CloseHandle(d->wake_timer);
        d->wake_timer = NULL;
    }
#endif
    request_frame(d);
}
