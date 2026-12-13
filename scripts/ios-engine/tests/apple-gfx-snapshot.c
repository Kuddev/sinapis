/* SPDX-License-Identifier: GPL-2.0-or-later
 * Run with apple-gfx-snapshot.py. Model the root and IRQ registers touched by
 * reims-vgpu 3b74486 device/{lifecycle,root}.rs, including in_place_loses_root_fifo,
 * pause preservation, precopy flush, and deferred resume.
 */
#include <assert.h>
#include <errno.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef enum {
    RUN_STATE_RUNNING, RUN_STATE_SAVE_VM, RUN_STATE_PAUSED, RUN_STATE_FINISH_MIGRATE
} RunState;
typedef struct { uint8_t *data; size_t length; } RvgBytes;
typedef struct {
    bool root, fifo, paused;
    uint8_t enabled, stamp;
    unsigned resumes, pauses, unpauses;
} Device;
typedef struct { uint32_t width, height; } DisplaySurface;
typedef struct {
    DisplaySurface *surface;
    void *target, *con;
    int sinapis_display;
    bool rendering, cursor_pending;
    uint32_t saved_width, saved_height;
} AppleGFXDisplay;
typedef struct NotifierWithReturn NotifierWithReturn;
typedef struct Error Error;
typedef enum { PRECOPY_NOTIFY_SETUP } PrecopyNotifyReason;
typedef struct { PrecopyNotifyReason reason; } PrecopyNotifyData;
struct NotifierWithReturn {
    int (*notify)(NotifierWithReturn *n, void *data, Error **errp);
};
typedef struct {
    Device *pgdev;
    bool quiescing, paused, resume_pending;
    NotifierWithReturn precopy;
    RvgBytes suspended;
    uint32_t blob_size, num_displays;
    uint8_t blob[64];
    void *mapper;
    unsigned irq_pending;
    uint32_t mapper_size;
    uint8_t *mapper_blob;
    bool mapper_used;
    AppleGFXDisplay displays[1];
} AppleGFXState;
typedef enum { RESET_TYPE_COLD, RESET_TYPE_SNAPSHOT_LOAD } ResetType;
typedef struct { AppleGFXState common; } AppleGFXMMIOState, Object;

static bool g_migrating;
static bool g_running = true;

#define RVG_OK 0
#define MiB (1024U * 1024U)
#define APPLE_GFX_MMIO(obj) (obj)
#define container_of(ptr, type, member) ((type *)((char *)(ptr) - offsetof(type, member)))
#define migration_is_running() (g_migrating)
#define runstate_is_running() (g_running)
#define error_setg(errp, ...) ((void)(errp))
#define error_report(...) ((void)0)
#define qatomic_read(p) (*(p))
#define g_free(p) free(p)
#define g_clear_pointer(pp, destroy) do { void *_p = *(pp); *(pp) = NULL; if (_p) { destroy(_p); } } while (0)
#define update_cursor(d) ((void)(d))
#define rvg_device_reset(d) rvg_device_stop(d)
#define AIO_WAIT_WHILE(ctx, busy) assert(!(busy))
#define surface_width(s) ((s)->width)
#define surface_height(s) ((s)->height)
#define set_mode(...) assert(false)
#define rvg_frame_target_release(...) assert(false)
#define dpy_gfx_replace_surface(...) assert(false)
#define sinapis_display_mode(...) ((void)0)
#define sinapis_display_invalidate(...) ((void)0)
#define new_frame_handler_bh(d) ((void)0)
#define rvg_device_will_suspend(d) ((void)0)
#define rvg_bytes_free(bytes) free((bytes).data)

static void rvg_device_pause(Device *d)
{
    assert(!d->paused);
    d->paused = true;
    d->pauses++;
}

static void rvg_device_unpause(Device *d)
{
    assert(d->paused);
    d->paused = false;
    d->unpauses++;
}

static int rvg_device_finish_suspend(Device *d, RvgBytes *state)
{
    state->length = 2;
    state->data = malloc(state->length);
    state->data[0] = d->enabled;
    state->data[1] = d->stamp;
    d->fifo = false; /* finish_suspend retains the root mapping. */
    return RVG_OK;
}

void rvg_device_stop(Device *d)
{
    if (d->root) {
        d->root = d->fifo = false;
        d->enabled = d->stamp = 0;
    }
}

static int rvg_device_will_resume(Device *d, const uint8_t *data, size_t len, void *err)
{
    if (len != 2) {
        return -1;
    }
    d->enabled = data[0];
    d->stamp = data[1];
    return RVG_OK;
}

static void rvg_device_did_resume(Device *d)
{
    /* set_root_page tears down a surviving root before resume_root_fifo. */
    rvg_device_stop(d);
    d->root = true;
    d->fifo = d->enabled;
    d->resumes++;
}

#include "callbacks.inc"

int main(void)
{
    Device gpu = { .root = true, .fifo = true, .enabled = 1, .stamp = 7 };
    AppleGFXState s = { .pgdev = &gpu, .num_displays = 1 };

    /* 1. Running savevm -> cont preserves FIFO and registers. */
    assert(!apple_gfx_vm_changed(&s, false, RUN_STATE_SAVE_VM));
    assert(!apple_gfx_pre_save(&s));
    assert(!apple_gfx_vm_changed(&s, true, RUN_STATE_RUNNING));
    assert(gpu.fifo && gpu.stamp == 7 && gpu.resumes == 1);

    /* 2. Normal pause keeps FIFO/tasks alive, and unpause pairs cleanly. */
    g_migrating = false;
    g_running = false;
    assert(!apple_gfx_vm_changed(&s, false, RUN_STATE_PAUSED));
    assert(s.paused && gpu.paused && gpu.fifo && gpu.pauses == 1);
    g_running = true;
    assert(!apple_gfx_vm_changed(&s, true, RUN_STATE_RUNNING));
    assert(!s.paused && !gpu.paused && gpu.unpauses == 1 && gpu.resumes == 1);

    /* 3. Paused savevm flushes tasks in precopy setup before RAM iteration. */
    g_running = false;
    assert(!apple_gfx_vm_changed(&s, false, RUN_STATE_PAUSED));
    assert(s.paused && gpu.paused);
    PrecopyNotifyData setup = { .reason = PRECOPY_NOTIFY_SETUP };
    Error *err = NULL;
    assert(!apple_gfx_precopy(&s.precopy, &setup, &err));
    assert(!s.paused && !gpu.paused && s.suspended.data && !gpu.root);
    assert(!apple_gfx_pre_save(&s));
    g_running = true;
    assert(!apple_gfx_vm_changed(&s, true, RUN_STATE_RUNNING));
    assert(gpu.fifo && gpu.stamp == 7 && gpu.resumes == 2);

    /* 4. Replace a paused device with the incoming snapshot, deferring did_resume. */
    gpu.stamp = 9;
    g_running = false;
    assert(!apple_gfx_vm_changed(&s, false, RUN_STATE_PAUSED));
    assert(!apple_gfx_pre_load(&s));
    assert(!apple_gfx_post_load(&s, 1));
    assert(s.quiescing && s.resume_pending && !gpu.fifo && gpu.resumes == 2);

    /* A duplicate pause notification while resume_pending must not call rvg_device_pause. */
    unsigned pauses_before = gpu.pauses;
    assert(!apple_gfx_vm_changed(&s, false, RUN_STATE_PAUSED));
    assert(!s.paused && gpu.pauses == pauses_before);

    /* A save before cont must preserve the accepted blob (including precopy setup). */
    assert(!apple_gfx_precopy(&s.precopy, &setup, &err));
    assert(!apple_gfx_pre_save(&s));
    assert(!s.suspended.data && s.blob[1] == 7);

    /* A second load supersedes it, and only cont starts work once. */
    assert(!apple_gfx_pre_load(&s));
    s.blob[1] = 11;
    assert(!apple_gfx_post_load(&s, 1));
    assert(!gpu.fifo && gpu.resumes == 2);
    g_running = true;
    assert(!apple_gfx_vm_changed(&s, true, RUN_STATE_RUNNING));
    assert(gpu.fifo && gpu.stamp == 11 && gpu.resumes == 3);
    assert(!s.quiescing && !s.suspended.data && !s.resume_pending);

    /* 5. Snapshot-load resets stay deferred; cold reset exits no-mapping phase. */
    AppleGFXMMIOState mmio = { .common = s };
    AppleGFXState *state = &mmio.common;
    for (int i = 0; i < 2; i++) {
        apple_gfx_mmio_reset(&mmio, RESET_TYPE_SNAPSHOT_LOAD);
        assert(!apple_gfx_pre_load(state));
        assert(!apple_gfx_post_load(state, 1));
        assert(!gpu.fifo && gpu.resumes == 3);
    }
    apple_gfx_mmio_reset(&mmio, RESET_TYPE_COLD);
    assert(!apple_gfx_vm_changed(state, true, RUN_STATE_RUNNING));
    assert(!gpu.fifo && !state->resume_pending && gpu.resumes == 4);

    assert(!apple_gfx_pre_load(state));
    state->blob_size = 1;
    assert(apple_gfx_post_load(state, 1) == -EINVAL);
    assert(gpu.resumes == 4 && state->quiescing);
    return 0;
}
