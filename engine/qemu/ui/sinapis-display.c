/* SPDX-License-Identifier: Apache-2.0
 * Event-driven Apple-PV and VirtIO scanout into the versioned Sinapis frame bus.
 * GPU readback and pixel conversion run together on the render worker.
 */
#include "qemu/osdep.h"
#include "qemu/error-report.h"
#include "qemu/timer.h"
#include "qapi/error.h"
#include "qapi/qapi-commands-ui.h"
#include "qapi/qapi-events-ui.h"
#include "ui/sinapis-display.h"
#ifdef CONFIG_PIXMAN
#include "ui/console.h"
#endif
#include "ui/sinapis_frames.h"
#include "sinapis-pixels.h"
#ifdef _WIN32
#include "qemu/main-loop.h"
#include <io.h>
#include <windows.h>
#include "sinapis-d3d11.h"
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
    uint32_t preferred_slots;
    unsigned first, end, left, right;
    uint64_t generation;
    uint64_t *row_versions;
    uint8_t *scratch;
#ifdef _WIN32
    SinapisD3D11 *shared;
#endif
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
        sinapis_d3d11_retire(w->shared);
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
    w->slot = sinapis_frame_begin_preferred(w->frames, w->preferred_slots);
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

uint8_t *sinapis_display_readback(SinapisFrameWrite *w, size_t *stride)
{
    if (!w || w->scale != 1 || w->slot < 0) {
        return NULL;
    }
    /* A failed readback can leave any subset of the old rows overwritten. */
    memset(w->row_versions + w->slot * w->out_height, 0,
           w->out_height * sizeof(*w->row_versions));
    *stride = w->stride;
    return slot_pixels(w, w->slot);
}

static void convert_bgra(SinapisFrameWrite *w, const uint8_t *pixels, size_t stride)
{
    if (!w || !pixels) {
        return;
    }
    uint8_t *out = slot_pixels(w, w->slot);
    uint8_t *previous = w->previous >= 0 ? slot_pixels(w, w->previous) : NULL;
    uint64_t *versions = w->row_versions + w->slot * w->out_height;
    size_t row_bytes = w->out_width * 4;
    if (pixels == out) {
        if (stride != w->stride) {
            return;
        }
        unsigned first = 0, end = w->out_height;
        unsigned normalize = 0;
        if (previous) {
            /* The last publication is opaque. Byte-identical rows need
             * neither an RGB comparison nor another write to the slot. */
            while (first < end && !memcmp(out + first * stride,
                                          previous + first * stride, row_bytes)) {
                first++;
            }
            normalize = first;
            while (first < end && same_rgb(out + first * stride,
                                           previous + first * stride, w->out_width)) {
                first++;
            }
            if (first == end) {
                return;
            }
            while (end > first + 1 && !memcmp(out + (end - 1) * stride,
                                               previous + (end - 1) * stride, row_bytes)) {
                end--;
            }
            /* A visible change is certain now. Repair alpha-only rows
             * while still in cache, keeping them out of the dirty bounds. */
            while (end > first + 1 && same_rgb(out + (end - 1) * stride,
                                               previous + (end - 1) * stride, w->out_width)) {
                end--;
                uint8_t *row = out + end * stride;
                opaque_row(row, row, w->out_width);
            }
        }
        for (unsigned y = normalize; y < end; y++) {
            uint8_t *row = out + y * stride;
            opaque_row(row, row, w->out_width);
        }
        for (unsigned y = 0; y < w->out_height; y++) {
            versions[y] = w->generation;
        }
        w->first = first;
        w->end = end;
        return;
    }
    if (stride < (size_t)w->width * 4) {
        return;
    }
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

/* Both images now have opaque alpha. Only compare columns outside the
 * current bounds; a full-width change stops the search immediately. */
static void bound_columns(SinapisFrameWrite *w)
{
    unsigned width = w->out_width;
    if (w->previous < 0) {
        w->left = 0;
        w->right = width;
        return;
    }
    const uint8_t *out = slot_pixels(w, w->slot);
    const uint8_t *last = slot_pixels(w, w->previous);
    unsigned left = width, right = 0;
    for (unsigned y = w->first; y < w->end && (left || right < width); y++) {
        const uint8_t *a = out + (size_t)y * w->stride;
        const uint8_t *b = last + (size_t)y * w->stride;
        if (left && memcmp(a, b, 4 * left)) {
            unsigned x = 0;
            while (x < left && load_pixel(a + x * 4) == load_pixel(b + x * 4)) {
                x++;
            }
            left = x;
        }
        if (right < width && memcmp(a + 4 * right, b + 4 * right, 4 * (width - right))) {
            unsigned x = width;
            while (x > right && load_pixel(a + (x - 1) * 4) == load_pixel(b + (x - 1) * 4)) {
                x--;
            }
            right = x;
        }
    }
    w->left = left;
    w->right = right;
}

void sinapis_display_convert(SinapisFrameWrite *w, const uint8_t *pixels, size_t stride)
{
    convert_bgra(w, pixels, stride);
    if (!w || !w->end) {
        return;
    }
    bound_columns(w);
#ifdef _WIN32
    if (!w->shared) {
        return;
    }
    SinapisD3D11 *d = w->shared;
    if (!d->initialized) {
        sinapis_d3d11_init(d, w->out_width, w->out_height);
    }
    /* F7 is single-producer. Unchanged and cancelled jobs advance generation
     * but not seq. Predict exactly the value sinapis_frame_commit will use. */
    uint64_t seq = atomic_load_explicit(&w->frames->seq, memory_order_relaxed) + 1;
    uint8_t *out = slot_pixels(w, w->slot);
    sinapis_d3d11_damage(d, w->left, w->first, w->right, w->end);
    if ((unsigned)w->slot < d->texture_count &&
        sinapis_d3d11_upload(d, w->slot, seq, out, w->stride)) {
        w->frames->slots[w->slot].reserved2 = SINAPIS_FRAME_D3D11;
    }
#endif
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
            w->left, w->first, w->right - w->left, w->end - w->first
        };
        sinapis_frame_commit(f, slot, now);
        w->previous = slot;
        qapi_event_send_sinapis_frame(id, atomic_load_explicit(&f->seq, memory_order_acquire), now);
    } else {
        /* Conversion may have replaced an older, now unleased sequence. */
#ifdef _WIN32
        if (w->shared && w->end) {
            /* The next dirty range is relative to the last publication,
             * not to the image already submitted by the cancelled job. */
            sinapis_d3d11_invalidate(w->shared, slot);
        }
#endif
        f->slots[slot].seq = 0;
        atomic_store_explicit(&f->slots[slot].state, 0, memory_order_release);
    }
    w->slot = -1;
    binding_unref(w);
}

#ifdef CONFIG_PIXMAN
/* The software VirtIO GPU already owns a CPU surface. Borrow it only inside
 * the main-loop callback. Never retain a pointer across a surface switch. */
static DisplayChangeListener desktop_listener;

static void desktop_present(void *opaque)
{
    DisplayChangeListener *dcl = opaque;
    DisplaySurface *s = qemu_console_surface(dcl->con);
    if (!s || surface_is_placeholder(s) || !sinapis_display_due(0)) {
        return;
    }
    int width = surface_width(s), height = surface_height(s);
    SinapisFrameWrite *w = sinapis_display_begin(0, width, height);
    if (!w) {
        /* The last guest update can arrive with every slot leased. */
        sinapis_display_due(0);
        return;
    }
    pixman_format_code_t format = surface_format(s);
    if (format == PIXMAN_x8r8g8b8 || format == PIXMAN_a8r8g8b8) {
        sinapis_display_convert(w, surface_data(s), surface_stride(s));
    } else {
        /* Convert unusual channel layouts directly into the leased slot at
         * 1:1. Box filtering needs at most four temporary source rows. */
        size_t pitch = 0;
        uint8_t *dst = sinapis_display_readback(w, &pitch);
        pixman_image_t *image = pixman_image_create_bits(PIXMAN_x8r8g8b8,
                                    width, dst ? height : w->scale, (uint32_t *)dst, pitch);
        if (!image) {
            sinapis_display_finish(0, w, false);
            return;
        }
        if (dst) {
            pixman_image_composite32(PIXMAN_OP_SRC, s->image, NULL, image,
                                     0, 0, 0, 0, 0, 0, width, height);
        } else {
            dst = slot_pixels(w, w->slot);
            pitch = w->stride;
            memset(w->row_versions + w->slot * w->out_height, 0,
                   w->out_height * sizeof(*w->row_versions));
            for (unsigned y = 0; y < w->out_height; y++) {
                unsigned src_y = y * w->scale;
                unsigned n = MIN(w->scale, w->height - src_y);
                pixman_image_composite32(PIXMAN_OP_SRC, s->image, NULL, image,
                                         0, src_y, 0, 0, 0, 0, width, n);
                box_row(dst + y * pitch, (uint8_t *)pixman_image_get_data(image),
                        pixman_image_get_stride(image), width, n, w->scale);
            }
        }
        sinapis_display_convert(w, dst, pitch);
        pixman_image_unref(image);
    }
    sinapis_display_finish(0, w, true);
}

static void desktop_switch(DisplayChangeListener *dcl, DisplaySurface *s)
{
    bool active = s && !surface_is_placeholder(s);
    sinapis_display_mode(0, active ? surface_width(s) : 0,
                            active ? surface_height(s) : 0);
    if (active) {
        sinapis_display_invalidate(0);
        desktop_present(dcl);
    }
}

static void desktop_update(DisplayChangeListener *dcl, int x, int y, int w, int h)
{
    if (sinapis_display_watched(0)) {
        desktop_present(dcl);
    }
}

static const DisplayChangeListenerOps desktop_ops = {
    .dpy_name = "sinapis-virtio",
    .dpy_gfx_switch = desktop_switch,
    .dpy_gfx_update = desktop_update,
};

static void desktop_attach(void)
{
    QemuConsole *con = qemu_console_lookup_by_index(0);
    if (!con || !qemu_console_is_graphic(con) || desktop_listener.ops) {
        return;
    }
    desktop_listener.ops = &desktop_ops;
    desktop_listener.con = con;
    sinapis_display_register(&desktop_listener, desktop_present);
    register_displaychangelistener(&desktop_listener);
}
#endif

SinapisDisplayInfo *qmp_x_sinapis_display_info(uint32_t display, Error **errp)
{
#ifdef CONFIG_PIXMAN
    if (!display && !displays[0].request &&
        g_strcmp0(g_getenv("SINAPIS_VIRTIO_SCANOUT"), "1") == 0) {
        desktop_attach();
    }
#endif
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
    w->preferred_slots = g_strcmp0(g_getenv("SINAPIS_FRAME_TEXTURES"), "2") == 0
                         ? 2 : SINAPIS_FRAME_SLOTS;
    w->row_versions = g_new0(uint64_t, SINAPIS_FRAME_SLOTS * height);
    w->scratch = scale > 1 ? g_malloc(width * 4) : NULL;
    d->fps = fps;
    d->binding = w;
#ifdef _WIN32
    w->shared = sinapis_d3d11_new(path);
    if (w->shared) {
        w->shared->texture_count = w->preferred_slots;
    }
    d->wake_timer = CreateWaitableTimerExW(NULL, NULL, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION,
                                           TIMER_MODIFY_STATE | SYNCHRONIZE);
    if (d->wake_timer && qemu_add_wait_object(d->wake_timer, wake_main_loop, d) < 0) {
        CloseHandle(d->wake_timer);
        d->wake_timer = NULL;
    }
#endif
    request_frame(d);
}
