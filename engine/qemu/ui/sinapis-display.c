/* SPDX-License-Identifier: Apache-2.0
 * Event-driven Apple-PV readback into the versioned Sinapis frame bus.
 * All calls run under QEMU's BQL; the GPU readback itself stays on its worker.
 */
#include "qemu/osdep.h"
#include "qemu/error-report.h"
#include "qemu/timer.h"
#include "qapi/error.h"
#include "qapi/qapi-commands-ui.h"
#include "qapi/qapi-events-ui.h"
#include "ui/sinapis-display.h"
#include "ui/sinapis_frames.h"
#ifdef _WIN32
#include <io.h>
#include <windows.h>
#else
#include <sys/mman.h>
#endif

#define DISPLAY_LIMIT 16
typedef struct SinapisDisplay {
    void *opaque;
    SinapisDisplayRequest request;
    QEMUTimer *timer;
    uint32_t width, height, scale, fps;
    uint32_t out_width, out_height, stride;
    size_t slot_bytes;
    int64_t next_ns;
    struct sinapis_frames *frames;
    size_t bytes;
} SinapisDisplay;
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
    if (d->frames && d->request &&
        atomic_load_explicit(&d->frames->subscribers, memory_order_acquire)) {
        d->request(d->opaque);
    }
}

static void unbind(SinapisDisplay *d)
{
    if (d->timer) {
        timer_del(d->timer);
    }
    if (d->frames) {
#ifdef _WIN32
        UnmapViewOfFile(d->frames);
#else
        munmap(d->frames, d->bytes);
#endif
    }
    d->frames = NULL;
    d->bytes = 0;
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

bool sinapis_display_watched(int id)
{
    return id >= 0 && id < DISPLAY_LIMIT && displays[id].frames != NULL &&
           atomic_load_explicit(&displays[id].frames->subscribers, memory_order_acquire);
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
        return false;
    }
    return true;
}

void sinapis_display_publish(int id, const uint8_t *pixels, uint32_t stride,
                            uint32_t width, uint32_t height)
{
    if (!sinapis_display_watched(id)) {
        return;
    }
    SinapisDisplay *d = &displays[id];
    if (d->width != width || d->height != height || !pixels ||
        stride < (size_t)width * 4) {
        return;
    }
    uint64_t now = qemu_clock_get_ns(QEMU_CLOCK_REALTIME);
    if (now < d->next_ns) {
        return;
    }
    /* Bound readback retries even when every slot is held by a reader. */
    d->next_ns = now + 1000000000 / d->fps;
    timer_del(d->timer);
    struct sinapis_frames *f = d->frames;
    int slot = sinapis_frame_begin(f);
    if (slot < 0) {
        return;
    }
    /* Cache the validated layout; readers cannot redirect our writes by
     * changing the shared header after bind. */
    uint8_t *out = (uint8_t *)f + SINAPIS_FRAME_HEADER_BYTES +
                   (size_t)slot * d->slot_bytes;
    for (uint32_t y = 0; y < d->out_height; y++) {
        const uint8_t *row = pixels + (size_t)y * d->scale * stride;
        uint8_t *dst = out + (size_t)y * d->stride;
        if (d->scale == 1) {
            memcpy(dst, row, width * 4);
        } else {
            for (uint32_t x = 0; x < d->out_width; x++) {
                unsigned sum[3] = {0};
                uint32_t nx = MIN(d->scale, width - x * d->scale);
                uint32_t ny = MIN(d->scale, height - y * d->scale);
                for (uint32_t yy = 0; yy < ny; yy++) {
                    const uint8_t *sample = row + (size_t)yy * stride +
                                            x * d->scale * 4;
                    for (uint32_t xx = 0; xx < nx; xx++) {
                        for (unsigned c = 0; c < 3; c++) {
                            sum[c] += sample[xx * 4 + c];
                        }
                    }
                }
                for (unsigned c = 0; c < 3; c++) {
                    dst[x * 4 + c] = (sum[c] + nx * ny / 2) / (nx * ny);
                }
            }
        }
        /* The upstream x8r8g8b8 readback does not promise an opaque alpha byte. */
        for (uint32_t x = 0; x < d->out_width; x++) {
            dst[x * 4 + 3] = 255;
        }
    }
    f->slots[slot].dirty_count = 1;
    f->slots[slot].dirty[0] = (struct sinapis_dirty_rect){0, 0, d->out_width, d->out_height};
    sinapis_frame_commit(f, slot, now);
    qapi_event_send_sinapis_frame(id, atomic_load_explicit(&f->seq, memory_order_acquire), now);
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
    d->frames = frames;
    d->bytes = bytes;
    d->fps = fps;
    d->scale = scale;
    d->out_width = width;
    d->out_height = height;
    d->stride = stride;
    d->slot_bytes = (size_t)stride * height;
    request_frame(d);
}
