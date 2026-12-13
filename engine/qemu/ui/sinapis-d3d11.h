/* SPDX-License-Identifier: Apache-2.0
 * Optional F7 companions. Include sinapis_frames.h before this private header.
 */
#ifndef SINAPIS_D3D11_H
#define SINAPIS_D3D11_H

#include <glib.h>
#include <stdbool.h>
#ifdef _WIN32
#include <d3d11.h>
#include <dxgi1_2.h>

typedef struct SinapisD3D11Slot {
    ID3D11Texture2D *texture;
    IDXGIKeyedMutex *mutex;
    HANDLE handle;
    bool disabled;
} SinapisD3D11Slot;

static inline void sinapis_d3d11_close_slot(SinapisD3D11Slot *s)
{
    if (s->handle) {
        CloseHandle(s->handle);
    }
    if (s->mutex) {
        s->mutex->lpVtbl->Release(s->mutex);
    }
    if (s->texture) {
        s->texture->lpVtbl->Release(s->texture);
    }
    *s = (SinapisD3D11Slot){0};
}
#endif

typedef struct SinapisUploadRect {
    uint32_t left, top, right, bottom;
} SinapisUploadRect;

typedef struct SinapisD3D11 {
    char *digest;
    uint32_t conflicts, texture_count;
    uint32_t width, height;
    SinapisUploadRect pending[SINAPIS_FRAME_SLOTS];
    uint64_t keys[SINAPIS_FRAME_SLOTS];
#ifdef _WIN32
    bool initialized;
    HMODULE module;
    ID3D11Device *device;
    ID3D11DeviceContext *context;
    SinapisD3D11Slot slots[SINAPIS_FRAME_SLOTS];
#endif
} SinapisD3D11;

/* Each texture lags by a different set of frames. A CPU-only publication
 * (e.g. a keyed mutex timeout) must still contribute damage to every slot. */
static inline void sinapis_d3d11_damage(SinapisD3D11 *d, uint32_t left, uint32_t top,
                                        uint32_t right, uint32_t bottom)
{
    for (unsigned i = 0; i < SINAPIS_FRAME_SLOTS; i++) {
        SinapisUploadRect *p = &d->pending[i];
        p->left = p->bottom ? MIN(p->left, left) : left;
        p->top = p->bottom ? MIN(p->top, top) : top;
        p->right = MAX(p->right, right);
        p->bottom = MAX(p->bottom, bottom);
    }
}

static inline void sinapis_d3d11_invalidate(SinapisD3D11 *d, unsigned i)
{
    d->pending[i] = (SinapisUploadRect){ 0, 0, d->width, d->height };
}

static inline const uint8_t *sinapis_d3d11_source(SinapisUploadRect r,
                                                  const uint8_t *pixels, uint32_t stride)
{
    return pixels + (size_t)r.top * stride + 4 * r.left;
}

static inline char *sinapis_d3d11_name(const char *digest, unsigned slot)
{
    return g_strdup_printf("Local\\Sinapis.F7.%s.%u", digest, slot);
}

static inline SinapisD3D11 *sinapis_d3d11_new(const char *path)
{
    if (g_strcmp0(g_getenv("SINAPIS_D3D11_SHARED"), "1") != 0) {
        return NULL;
    }
    SinapisD3D11 *d = g_new0(SinapisD3D11, 1);
    d->texture_count = SINAPIS_FRAME_SLOTS;
    d->digest = g_compute_checksum_for_string(G_CHECKSUM_SHA256, path, -1);
    return d;
}

static inline gpointer sinapis_d3d11_destroy(gpointer opaque)
{
    SinapisD3D11 *d = opaque;
#ifdef _WIN32
    for (unsigned i = 0; i < SINAPIS_FRAME_SLOTS; i++) {
        sinapis_d3d11_close_slot(&d->slots[i]);
    }
    if (d->context) {
        d->context->lpVtbl->Release(d->context);
    }
    if (d->device) {
        d->device->lpVtbl->Release(d->device);
    }
    if (d->module) {
        FreeLibrary(d->module);
    }
#endif
    g_free(d->digest);
    g_free(d);
    return NULL;
}

#ifdef _WIN32
/* Called after the last job's BH. Driver teardown can stall the BQL. */
static inline void sinapis_d3d11_retire(SinapisD3D11 *d)
{
    if (!d) {
        return;
    }
    if (d->module) {
        GThread *thread = g_thread_try_new("f7-d3d-release", sinapis_d3d11_destroy,
                                           d, NULL);
        if (thread) {
            g_thread_unref(thread);
            return;
        }
    }
    sinapis_d3d11_destroy(d);
}

static inline void sinapis_d3d11_create_slot(SinapisD3D11 *d, unsigned i,
                                             const D3D11_TEXTURE2D_DESC *desc)
{
    /* Local GUIDs avoid a dependency on dxguid.lib. */
    static const GUID resource1_iid = {
        0x30961379, 0x4609, 0x4a41, {0x99, 0x8e, 0x54, 0xfe, 0x56, 0x7e, 0xe0, 0xc1}
    };
    static const GUID mutex_iid = {
        0x9d8e1289, 0xd7b3, 0x465f, {0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}
    };
    ID3D11Device *device = d->device;
    IDXGIResource1 *resource = NULL;
    ID3D11Texture2D *tex = NULL;
    HRESULT hr = device->lpVtbl->CreateTexture2D(device, desc, NULL, &tex);
    if (hr != S_OK) {
        return;
    }
    d->slots[i].texture = tex;
    if (tex->lpVtbl->QueryInterface(tex, &mutex_iid, (void **)&d->slots[i].mutex) != S_OK ||
        tex->lpVtbl->QueryInterface(tex, &resource1_iid, (void **)&resource) != S_OK) {
        return;
    }
    g_autofree char *name = sinapis_d3d11_name(d->digest, i);
    g_autofree gunichar2 *wide = g_utf8_to_utf16(name, -1, NULL, NULL, NULL);
    HANDLE handle = NULL;
    hr = resource->lpVtbl->CreateSharedHandle(resource, NULL, DXGI_SHARED_RESOURCE_READ,
                                               (LPCWSTR)wide, &handle);
    resource->lpVtbl->Release(resource);
    if (hr == S_OK) {
        d->slots[i].handle = handle;
    } else if (hr == DXGI_ERROR_NAME_ALREADY_EXISTS ||
               hr == HRESULT_FROM_WIN32(ERROR_ALREADY_EXISTS)) {
        d->conflicts |= 1u << i;
    }
}

static inline void sinapis_d3d11_init(SinapisD3D11 *d, uint32_t width, uint32_t height)
{
    d->initialized = true;
    d->width = width;
    d->height = height;
    sinapis_d3d11_damage(d, 0, 0, width, height);
    d->module = LoadLibraryExW(L"d3d11.dll", NULL, LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!d->module) {
        return;
    }
    PFN_D3D11_CREATE_DEVICE create = (PFN_D3D11_CREATE_DEVICE)(void *)
        GetProcAddress(d->module, "D3D11CreateDevice");
    if (!create || create(NULL, D3D_DRIVER_TYPE_HARDWARE, NULL,
                          D3D11_CREATE_DEVICE_BGRA_SUPPORT, NULL, 0, D3D11_SDK_VERSION,
                          &d->device, NULL, &d->context) != S_OK) {
        return;
    }
    const D3D11_TEXTURE2D_DESC desc = {
        .Width = width, .Height = height, .MipLevels = 1, .ArraySize = 1,
        .Format = DXGI_FORMAT_B8G8R8A8_UNORM, .SampleDesc.Count = 1,
        .Usage = D3D11_USAGE_DEFAULT, .BindFlags = D3D11_BIND_SHADER_RESOURCE,
        .MiscFlags = D3D11_RESOURCE_MISC_SHARED_NTHANDLE |
                     D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX,
    };
    for (unsigned i = 0; i < d->texture_count; i++) {
        sinapis_d3d11_create_slot(d, i, &desc);
        if (!d->slots[i].handle) {
            sinapis_d3d11_close_slot(&d->slots[i]);
        }
    }
}

/* One render job per binding serializes all immediate-context calls, even
 * when the QEMU thread pool dispatches consecutive jobs on different threads. */
static inline bool sinapis_d3d11_upload(SinapisD3D11 *d, unsigned i, uint64_t seq,
                                        const uint8_t *pixels, uint32_t stride)
{
    SinapisUploadRect r = d->pending[i];
    if (!seq || !d->slots[i].handle || d->slots[i].disabled ||
        r.left >= r.right || r.right > d->width ||
        r.top >= r.bottom || r.bottom > d->height) {
        return false;
    }
    IDXGIKeyedMutex *mutex = d->slots[i].mutex;
    HRESULT hr = mutex->lpVtbl->AcquireSync(mutex, d->keys[i], 0);
    if (hr != S_OK) {
        /* WAIT_TIMEOUT and WAIT_ABANDONED are both positive HRESULTs. */
        d->slots[i].disabled = hr != WAIT_TIMEOUT;
        return false;
    }
    ID3D11DeviceContext *ctx = d->context;
    ID3D11Resource *dst = (ID3D11Resource *)d->slots[i].texture;
    const D3D11_BOX box = { r.left, r.top, 0, r.right, r.bottom, 1 };
    bool full = !r.left && !r.top && r.right == d->width && r.bottom == d->height;
    ctx->lpVtbl->UpdateSubresource(ctx, dst, 0, full ? NULL : &box,
                                  sinapis_d3d11_source(r, pixels, stride), stride, 0);
    ctx->lpVtbl->Flush(ctx);
    bool valid = d->device->lpVtbl->GetDeviceRemovedReason(d->device) == S_OK;
    hr = mutex->lpVtbl->ReleaseSync(mutex, valid ? seq : 0);
    if (!valid || hr != S_OK) {
        d->slots[i].disabled = true;
        return false;
    }
    d->keys[i] = seq;
    d->pending[i] = (SinapisUploadRect){0};
    return true;
}
#endif
#endif
