/* SPDX-License-Identifier: MIT */
/* AArch64 LD4/ST4 byte interleaving including register wrap and page edges. */
#include <stdint.h>

enum { page = 16384, rounds = 1 << 17 };
static _Alignas(page) uint8_t input[2 * page], output[2 * page];
static _Alignas(16) uint8_t channels[4][16];
static unsigned errors;

#ifndef __linux__
static _Alignas(page) uint64_t root[2048], leaf[2048];

extern void pixel_vectors(void);
extern int pixel_fault(uintptr_t addr, uintptr_t hole);
__asm__(".text\n"
        ".arch_extension simd\n"
        ".balign 2048\n"
        "pixel_vectors: b pixel_abort\n"
        ".space 508\n"
        "b pixel_abort\n"
        ".space 1532\n"
        "pixel_abort: mrs x3, elr_el1; cmp x3, x4; b.ne .\n"
        "mrs x3, far_el1; cmp x3, x1; b.ne .\n"
        "mrs x3, esr_el1; ubfx x5, x3, #26, #6; cmp x5, #0x25; b.ne .\n"
        "and x3, x3, #127; cmp x3, x6; b.ne .\n"
        "cmp x0, x7; b.ne .\n"
        "add x4, x4, #4; msr elr_el1, x4; add w2, w2, #1; eret\n"
        "pixel_fault: mov x7, x0; mov w2, #0\n"
        "adr x4, test_ld4; mov x6, #7\n"
        "test_ld4: ld4 {v0.16b, v1.16b, v2.16b, v3.16b}, [x0], #64\n"
        "adr x4, test_st4; mov x6, #71\n"
        "test_st4: st4 {v0.16b, v1.16b, v2.16b, v3.16b}, [x0], #64\n"
        "mov w0, w2; ret\n");

static void setup(void)
{
    uint64_t ctl, access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    /* Identity map the executable and UART. The two alias pages are in
     * reverse order so a contiguous host transfer across the edge fails. */
    enum { ram = 0x70000000, normal = (1 << 10) | (3 << 8) };
    root[ram >> 25] = ram | normal | 1;
    root[0x20000000 >> 25] = 0x20000000 | (1 << 10) | (1 << 2) | 1;
    root[0x60000000 >> 25] = (uintptr_t)leaf | 3;
    for (int i = 0; i < 2; i++) {
        leaf[i] = (uintptr_t)&input[(1 - i) * page] | normal | 3;
        leaf[2 + i] = (uintptr_t)&output[(1 - i) * page] | normal | 3;
    }
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile("dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
                     "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
                     "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
                     :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root),
                        "r"(ctl | 1) : "memory");
}
#endif

#define CHECK(LANES, BYTES) do { \
    uint8_t *src = in + offset, *dst = out + offset; \
    for (int j = -1; j <= BYTES; j++) { \
        dst[j] = 0xa5; \
    } \
    __asm__ volatile(".arch_extension simd\n" \
                     "movi v30.16b, #255\n" \
                     "movi v31.16b, #255\n" \
                     "movi v0.16b, #255\n" \
                     "movi v1.16b, #255\n" \
                     "ld4 {v30." #LANES "b, v31." #LANES "b, v0." #LANES "b, v1." #LANES "b}, [%0], #" #BYTES "\n" \
                     "stp q30, q31, [%2]\n" \
                     "stp q0, q1, [%2, #32]\n" \
                     "st4 {v30." #LANES "b, v31." #LANES "b, v0." #LANES "b, v1." #LANES "b}, [%1], %3\n" \
                     : "+&r"(src), "+&r"(dst) : "r"(channels), "r"((uintptr_t)73) \
                     : "v30", "v31", "v0", "v1", "memory"); \
    errors |= src != in + offset + BYTES || dst != out + offset + 73; \
    errors |= out[offset - 1] != 0xa5 || out[offset + BYTES] != 0xa5; \
    for (int j = 0; j < 64; j++) { \
        errors |= channels[j % 4][j / 4] ^ (j < BYTES ? in[offset + j] : 0); \
        if (j < BYTES) { \
            errors |= out[offset + j] ^ in[offset + j]; \
        } \
    } \
} while (0)

uint64_t prepare(void)
{
#ifdef __linux__
    uint8_t *in = input, *out = output;
#else
    setup();
    uint8_t *in = (void *)0x60000000, *out = (void *)0x60008000;
#endif
    for (int j = 0; j < 2 * page; j++) {
        in[j] = 131 * j + (j >> 8);
    }
    for (int offset = page - 96; offset <= page + 32; offset++) {
        CHECK(8, 32);
        CHECK(16, 64);
    }
#ifndef __linux__
    /* The fifth page is absent. Both transfers must report the first
     * missing byte and the original instruction without writeback. */
    __asm__ volatile("msr daifset, #15; msr vbar_el1, %0; isb"
                     :: "r"(pixel_vectors) : "memory");
    errors |= pixel_fault(0x6000fff3, 0x60010000) != 2;
    errors |= pixel_fault(0x60010000, 0x60010000) != 2;
#endif
    /* The timed loop reads physical page zero through the identity map. */
    for (int i = 0; i < 109; i++) {
        input[i] = 131 * i;
    }
    return 4 * rounds;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension simd\n"
                     "1: ld4 {v0.16b, v1.16b, v2.16b, v3.16b}, [%1]\n"
                     "ld4 {v4.8b, v5.8b, v6.8b, v7.8b}, [%2]\n"
                     "st4 {v0.16b, v1.16b, v2.16b, v3.16b}, [%3]\n"
                     "st4 {v4.8b, v5.8b, v6.8b, v7.8b}, [%4]\n"
                     "subs %w0, %w0, #1\n"
                     "b.ne 1b\n"
                     : "+&r"(n)
                     : "r"(input), "r"(input + 77), "r"(output), "r"(output + 64)
                     : "v0", "v1", "v2", "v3", "v4", "v5", "v6", "v7", "cc", "memory");
    uint64_t sum = 0;
    for (int i = 0; i < 96; i++) {
        errors |= output[i] ^ input[i < 64 ? i : i + 13];
        sum = sum * 257 + output[i];
    }
    return sum;
}

int valid(uint64_t sum)
{
    return !errors && sum == UINT64_C(102169751682030416);
}
