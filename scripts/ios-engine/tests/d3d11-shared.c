/* SPDX-License-Identifier: Apache-2.0
 * cc -std=gnu11 d3d11-shared.c $(pkg-config --cflags --libs glib-2.0)
 * Run on Windows for the second-device GPU round trip (77 = unavailable).
 */
#include <inttypes.h>
#include <stdio.h>
#include <string.h>
#include "../../../engine/include/sinapis_frames.h"
#include "../../../engine/qemu/ui/sinapis-d3d11.h"
#ifdef _WIN32
#include <d3d11_1.h>
#endif

static void test_contract(void)
{
    const char *path = "C:\\Temp\\\xe8\x8a\xa5\xe5\xad\x90\\frames.f7";
    const uint64_t seq = (UINT64_C(1) << 40) + 17;
    struct sinapis_frames frames = {0};

    g_unsetenv("SINAPIS_D3D11_SHARED");
    g_assert_null(sinapis_d3d11_new(path));
    g_setenv("SINAPIS_D3D11_SHARED", "01", TRUE);
    g_assert_null(sinapis_d3d11_new(path));
    g_setenv("SINAPIS_D3D11_SHARED", "1", TRUE);
    SinapisD3D11 *d = sinapis_d3d11_new(path);
    g_assert_nonnull(d);
    g_autofree char *name = sinapis_d3d11_name(d->digest, 2);
    g_assert_cmpstr(name, ==, "Local\\Sinapis.F7."
                    "02e66cb6e7e91ee74acf6834433c1f6147b740c70fcc41ce820beb7c1d1f9f04.2");

    /* A cancelled upload must not bless a later CPU frame with the same key. */
    atomic_store(&frames.seq, seq - 1);
    atomic_store(&frames.subscribers, 1);
    int slot = sinapis_frame_begin(&frames);
    g_assert_cmpint(slot, ==, 1);
    frames.slots[slot].reserved2 = SINAPIS_FRAME_D3D11;
    atomic_store(&frames.slots[slot].state, 0);
    g_assert_cmpint(sinapis_frame_begin(&frames), ==, slot);
    sinapis_frame_commit(&frames, slot, 42);
    g_assert_cmpuint(frames.slots[slot].seq, ==, seq);
    g_assert_cmpuint(frames.slots[slot].reserved2, ==, 0);
    slot = sinapis_frame_begin(&frames);
    frames.slots[slot].reserved2 = SINAPIS_FRAME_D3D11;
    sinapis_frame_commit(&frames, slot, 43);
    g_assert_cmpuint(frames.slots[slot].seq, ==, seq + 1);
    g_assert_cmpuint(frames.slots[slot].reserved2, ==, SINAPIS_FRAME_D3D11);
    sinapis_d3d11_destroy(d);
    puts("F7: opt-in, UTF-8 name, cancelled upload and slot tag checks passed");
}

static void test_damage(void)
{
    enum { ROWS = 2556, WIDTH = 1179, PITCH = WIDTH * 4 };
    SinapisD3D11 d = { .width = WIDTH, .height = ROWS };
    uint8_t image[ROWS] = {0}, texture[SINAPIS_FRAME_SLOTS][ROWS] = {0};
    uint64_t submitted = 0;
    sinapis_d3d11_damage(&d, 0, 0, WIDTH, ROWS);
    for (unsigned n = 0; n < 120; n++) {
        unsigned i = n % SINAPIS_FRAME_SLOTS;
        unsigned first = 100 + n % 50;
        memset(image + first, n + 1, 32);
        sinapis_d3d11_damage(&d, 0, first, WIDTH, first + 32);
        SinapisUploadRect p = d.pending[i];
        g_assert_cmpuint(p.left, ==, 0);
        g_assert_cmpuint(p.right, ==, WIDTH);
        if (n < SINAPIS_FRAME_SLOTS) {
            g_assert_cmpuint(p.top, ==, 0);
            g_assert_cmpuint(p.bottom, ==, ROWS);
        } else if (n == 3) {
            g_assert_cmpuint(p.top, ==, 101);
            g_assert_cmpuint(p.bottom, ==, 135);
        }
        submitted += (p.bottom - p.top) * PITCH;
        memcpy(texture[i] + p.top, image + p.top, p.bottom - p.top);
        d.pending[i] = (SinapisUploadRect){0};
        g_assert_cmpmem(texture[i], ROWS, image, ROWS);
    }
    printf("F7: 120 moving bands, %" G_GUINT64_FORMAT " / %u BGRA bytes\n",
           (guint64)submitted, 120u * ROWS * PITCH);

    /* A busy texture skips an upload. Even a distant edit must survive
     * subsequent publications on other slots. */
    sinapis_d3d11_damage(&d, 0, 0, 1, 1);
    sinapis_d3d11_damage(&d, WIDTH - 1, ROWS - 1, WIDTH, ROWS);
    g_assert_cmpuint(d.pending[0].top, ==, 0);
    g_assert_cmpuint(d.pending[0].bottom, ==, ROWS);
    d.pending[0] = (SinapisUploadRect){0};
    sinapis_d3d11_invalidate(&d, 0);
    sinapis_d3d11_damage(&d, 2, 1, 3, 2);
    g_assert_cmpuint(d.pending[0].top, ==, 0);
    g_assert_cmpuint(d.pending[0].bottom, ==, ROWS);
    g_assert_cmpuint(d.pending[0].left, ==, 0);
    g_assert_cmpuint(d.pending[0].right, ==, WIDTH);
}

static void test_rectangles(void)
{
    enum { W = 1179, H = 2556, PITCH = (W * 4 + 63) & ~63, SIZE = PITCH * H };
    SinapisD3D11 d = { .width = W, .height = H };
    g_autofree uint8_t *image = g_malloc0(SIZE);
    g_autofree uint8_t *textures = g_malloc0(SIZE * SINAPIS_FRAME_SLOTS);
    uint64_t bytes = 0, bands = 0;
    sinapis_d3d11_damage(&d, 0, 0, W, H);
    for (unsigned n = 0; n < 120; n++) {
        unsigned i = n % SINAPIS_FRAME_SLOTS;
        unsigned x = W - 32 - n, y = H - 32 - n;
        for (unsigned j = 0; j < 32; j++) {
            memset(image + (y + j) * PITCH + 4 * x, n + 1, 32 * 4);
        }
        sinapis_d3d11_damage(&d, x, y, x + 32, y + 32);
        if (n == 6) {
            continue; /* Timeout: slot 0 owes six edits on its next turn. */
        }
        SinapisUploadRect r = d.pending[i];
        unsigned side = n == 9 ? 37 : 34;
        bool initial = n < SINAPIS_FRAME_SLOTS;
        g_assert_cmpuint(r.left, ==, initial ? 0 : x);
        g_assert_cmpuint(r.top, ==, initial ? 0 : y);
        g_assert_cmpuint(r.right, ==, initial ? W : x + side);
        g_assert_cmpuint(r.bottom, ==, initial ? H : y + side);
        const uint8_t *src = sinapis_d3d11_source(r, image, PITCH);
        uint8_t *dst = textures + i * SIZE;
        for (unsigned row = r.top; row < r.bottom; row++) {
            memcpy(dst + row * PITCH + 4 * r.left, src + (row - r.top) * PITCH,
                   (r.right - r.left) * 4);
        }
        bytes += (r.right - r.left) * (r.bottom - r.top) * 4;
        bands += W * (r.bottom - r.top) * 4;
        d.pending[i] = (SinapisUploadRect){0};
        g_assert_cmpmem(dst, SIZE, image, SIZE);
    }
    printf("F7: 120 local edits, 1 timeout, %" PRIu64 " rectangle vs %" PRIu64
           " band BGRA bytes\n", bytes, bands);
}

#ifdef _WIN32
enum { WIDTH = 5, HEIGHT = 3, STRIDE = 64 };

static void test_slot(SinapisD3D11 *writer, SinapisD3D11 *reader,
                      ID3D11Device1 *device1, unsigned i)
{
    static const GUID texture_iid = {
        0x6f15aaf2, 0xd208, 0x4e89, {0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}
    };
    static const GUID mutex_iid = {
        0x9d8e1289, 0xd7b3, 0x465f, {0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}
    };
    g_autofree char *name = sinapis_d3d11_name(writer->digest, i);
    g_autofree gunichar2 *wide = g_utf8_to_utf16(name, -1, NULL, NULL, NULL);
    ID3D11Device *device = reader->device;
    ID3D11DeviceContext *ctx = reader->context;
    ID3D11Texture2D *texture = NULL, *staging = NULL;
    ID3D11ShaderResourceView *srv = NULL;
    IDXGIKeyedMutex *mutex = NULL;
    D3D11_TEXTURE2D_DESC desc;
    uint8_t pixels[HEIGHT * STRIDE];
    uint64_t key = (UINT64_C(1) << 40) + 1 + i;

    g_assert_cmpint(device1->lpVtbl->OpenSharedResourceByName(device1, (LPCWSTR)wide,
                    DXGI_SHARED_RESOURCE_READ, &texture_iid, (void **)&texture), ==, S_OK);
    g_assert_cmpint(texture->lpVtbl->QueryInterface(texture, &mutex_iid,
                    (void **)&mutex), ==, S_OK);
    texture->lpVtbl->GetDesc(texture, &desc);
    g_assert_true(desc.Width == WIDTH && desc.Height == HEIGHT &&
                  desc.Format == DXGI_FORMAT_B8G8R8A8_UNORM &&
                  desc.MipLevels == 1 && desc.ArraySize == 1 && desc.SampleDesc.Count == 1 &&
                  desc.SampleDesc.Quality == 0 && desc.Usage == D3D11_USAGE_DEFAULT &&
                  desc.CPUAccessFlags == 0 && (desc.BindFlags & D3D11_BIND_SHADER_RESOURCE) &&
                  (desc.MiscFlags & D3D11_RESOURCE_MISC_SHARED_NTHANDLE) &&
                  (desc.MiscFlags & D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX));
    g_assert_cmpint(device->lpVtbl->CreateShaderResourceView(device,
                    (ID3D11Resource *)texture, NULL, &srv), ==, S_OK);
    desc.Usage = D3D11_USAGE_STAGING;
    desc.BindFlags = desc.MiscFlags = 0;
    desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    g_assert_cmpint(device->lpVtbl->CreateTexture2D(device, &desc, NULL, &staging), ==, S_OK);
    const SinapisUploadRect edits[] = {
        { 0, 0, WIDTH, HEIGHT }, { 0, 1, WIDTH, 2 }, { 0, 2, WIDTH, 3 },
        { 2, 0, 3, HEIGHT }, { WIDTH - 1, HEIGHT - 1, WIDTH, HEIGHT },
    };
    for (unsigned pass = 0; pass < G_N_ELEMENTS(edits); pass++, key += 7) {
        SinapisUploadRect r = edits[pass];
        for (unsigned y = r.top; y < r.bottom; y++) {
            for (unsigned x = 4 * r.left; x < 4 * r.right; x++) {
                unsigned n = y * STRIDE + x;
                pixels[n] = (uint8_t)(n + 31 * i + pass);
            }
        }
        sinapis_d3d11_damage(writer, r.left, r.top, r.right, r.bottom);
        g_assert_cmpuint(writer->pending[i].top, ==, r.top);
        g_assert_cmpuint(writer->pending[i].bottom, ==, r.bottom);
        g_assert_cmpuint(writer->pending[i].left, ==, r.left);
        g_assert_cmpuint(writer->pending[i].right, ==, r.right);
        g_assert_true(sinapis_d3d11_upload(writer, i, key, pixels, STRIDE));
        g_assert_cmpuint(writer->pending[i].bottom, ==, 0);
        g_assert_cmpint(mutex->lpVtbl->AcquireSync(mutex, (uint32_t)key, 0), ==, WAIT_TIMEOUT);
        g_assert_cmpint(mutex->lpVtbl->AcquireSync(mutex, key, 0), ==, S_OK);
        SinapisUploadRect busy = edits[(pass + 1) % G_N_ELEMENTS(edits)];
        sinapis_d3d11_damage(writer, busy.left, busy.top, busy.right, busy.bottom);
        g_assert_false(sinapis_d3d11_upload(writer, i, key + 1, pixels, STRIDE));
        g_assert_cmpuint(writer->pending[i].bottom, ==, busy.bottom);
        g_assert_cmpuint(writer->pending[i].left, ==, busy.left);
        g_assert_cmpuint(writer->keys[i], ==, key);
        ctx->lpVtbl->CopyResource(ctx, (ID3D11Resource *)staging, (ID3D11Resource *)texture);
        D3D11_MAPPED_SUBRESOURCE image;
        g_assert_cmpint(ctx->lpVtbl->Map(ctx, (ID3D11Resource *)staging, 0,
                        D3D11_MAP_READ, 0, &image), ==, S_OK);
        for (unsigned y = 0; y < HEIGHT; y++) {
            g_assert_cmpmem((uint8_t *)image.pData + y * image.RowPitch, WIDTH * 4,
                            pixels + y * STRIDE, WIDTH * 4);
        }
        ctx->lpVtbl->Unmap(ctx, (ID3D11Resource *)staging, 0);
        g_assert_cmpint(mutex->lpVtbl->ReleaseSync(mutex, key), ==, S_OK);
        g_assert_cmpint(mutex->lpVtbl->AcquireSync(mutex, key, 0), ==, S_OK);
        g_assert_cmpint(mutex->lpVtbl->ReleaseSync(mutex, key), ==, S_OK);
    }
    staging->lpVtbl->Release(staging);
    srv->lpVtbl->Release(srv);
    mutex->lpVtbl->Release(mutex);
    texture->lpVtbl->Release(texture);
}

static int test_devices(void)
{
    static const GUID device1_iid = {
        0xa04bfb29, 0x08ef, 0x43d6, {0xa4, 0x9c, 0xa9, 0xbd, 0xbd, 0xcb, 0xe6, 0x86}
    };
    g_autofree char *path = g_uuid_string_random();
    SinapisD3D11 *writer = sinapis_d3d11_new(path);
    SinapisD3D11 *reader = sinapis_d3d11_new(path);
    ID3D11Device1 *device1 = NULL;
    sinapis_d3d11_init(writer, WIDTH, HEIGHT);
    if (!writer->device || !writer->slots[0].handle) {
        fputs("D3D11 hardware or keyed NT sharing unavailable\n", stderr);
        sinapis_d3d11_destroy(reader);
        sinapis_d3d11_destroy(writer);
        return 77;
    }
    /* A duplicate publisher must not reuse the original named resources. */
    sinapis_d3d11_init(reader, WIDTH, HEIGHT);
    g_assert_cmpuint(reader->conflicts, ==, 7);
    g_assert_cmpint(reader->device->lpVtbl->QueryInterface(reader->device, &device1_iid,
                    (void **)&device1), ==, S_OK);
    for (unsigned i = 0; i < SINAPIS_FRAME_SLOTS; i++) {
        test_slot(writer, reader, device1, i);
    }
    device1->lpVtbl->Release(device1);
    sinapis_d3d11_destroy(reader);
    sinapis_d3d11_destroy(writer);
    puts("D3D11: NT collision, second device, SRV, keyed contention and BGRA pixels passed");
    return 0;
}
#endif

int main(int argc, char **argv)
{
    if (argc > 2 || (argc == 2 && strcmp(argv[1], "--contract"))) {
        return 2;
    }
    test_contract();
    test_damage();
    test_rectangles();
#ifdef _WIN32
    if (argc == 1) {
        return test_devices();
    }
#endif
    return 0;
}
