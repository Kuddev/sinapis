/* SPDX-License-Identifier: MIT */
/* AArch64 integer narrowing: compare both halves and FPSR.QC to scalar math. */
#include <stdint.h>

enum { truncating, signed_sat, unsigned_sat, to_unsigned };
enum { rounds = 1 << 17, qc = 1 << 27 };
typedef union {
    uint8_t b[16];
    uint16_t h[8];
    uint32_t s[4];
    uint64_t d[2];
} vector;
static _Alignas(16) vector in, out;
static unsigned errors;

static __attribute__((noinline)) void check(int op, int bits, int shift,
                                           int round, int top, uint64_t fpsr,
                                           uint64_t prior)
{
    int64_t mask = (1LL << bits) - 1;
    uint64_t packed = 0;
    for (int i = 0; i < 64 / bits; i++) {
        int64_t v = bits == 8 ? in.h[i] : in.s[i];
        if ((op == signed_sat || op == to_unsigned) && (v >> (bits * 2 - 1))) {
            v -= 1LL << (bits * 2);
        }
        if (round) {
            v += 1LL << (shift - 1);
        }
        v >>= shift;
        if (op != truncating) {
            int64_t hi = op == signed_sat ? mask >> 1 : mask;
            int64_t lo = op == signed_sat ? -hi - 1 : 0;
            if (v < lo || v > hi) {
                prior |= qc;
                v = v < lo ? lo : hi;
            }
        }
        packed |= (uint64_t)(v & mask) << (bits * i);
    }
    errors |= out.d[top] != packed || out.d[!top] != (top ? in.d[0] : 0);
    errors |= (fpsr & qc) != prior;
}

/* 目的寄存器与源重叠，能同时检查 2 后缀的低半保留和普通形式的高半清零。 */
#define CHECK(OP, NAME, BITS, SHIFT, ROUND, TOP, ARGS) do { \
    uint64_t fpsr; \
    __asm__ volatile(".arch_extension simd\n" \
                     "ldr q0, [%1]\nmsr fpsr, %3\n" \
                     NAME " v0." ARGS "\nmrs %0, fpsr\nstr q0, [%2]" \
                     : "=&r"(fpsr) : "r"(&in), "r"(&out), "r"(prior) \
                     : "v0", "memory"); \
    check(OP, BITS, SHIFT, ROUND, TOP, fpsr, prior); \
} while (0)

#define BOTH(OP, NAME, N, R, S8, S16) do { \
    CHECK(OP, NAME,     8, N, R, 0, "8b, v0.8h" S8); \
    CHECK(OP, NAME "2", 8, N, R, 1, "16b, v0.8h" S8); \
    CHECK(OP, NAME,     16, 2*N, R, 0, "4h, v0.4s" S16); \
    CHECK(OP, NAME "2", 16, 2*N, R, 1, "8h, v0.4s" S16); \
} while (0)

#define SHIFT(OP, NAME, R) do { \
    BOTH(OP, NAME, 1, R, ", #1", ", #2"); \
    BOTH(OP, NAME, 4, R, ", #4", ", #8"); \
    BOTH(OP, NAME, 8, R, ", #8", ", #16"); \
    CHECK(OP, NAME, 16, 1, R, 0, "4h, v0.4s, #1"); \
    CHECK(OP, NAME "2", 16, 1, R, 1, "8h, v0.4s, #1"); \
} while (0)

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    static const uint32_t edges[] = {
        0, 1, 0x7f, 0x80, 0xff, 0x100, 0x7fff, 0x8000, 0xffff, 0x10000,
        0x7fffffff, 0x80000000, 0x80008000, 0xffff8000, 0xffffffff
    };
    uint32_t state = 42;
    for (unsigned seed = 0; seed < 64; seed++) {
        uint64_t prior = seed == 0 || seed >= 48 ? qc : 0;
        for (int j = 0; j < 4; j++) {
            state = state * 1664525u + 1013904223u;
            in.s[j] = seed < sizeof(edges)/sizeof(edges[0]) ? edges[seed] : state;
        }
        BOTH(truncating, "xtn", 0, 0, "", "");
        BOTH(signed_sat, "sqxtn", 0, 0, "", "");
        BOTH(unsigned_sat, "uqxtn", 0, 0, "", "");
        BOTH(to_unsigned, "sqxtun", 0, 0, "", "");
        SHIFT(truncating, "shrn", 0);
        SHIFT(truncating, "rshrn", 1);
        SHIFT(signed_sat, "sqshrn", 0);
        SHIFT(signed_sat, "sqrshrn", 1);
        SHIFT(unsigned_sat, "uqshrn", 0);
        SHIFT(unsigned_sat, "uqrshrn", 1);
        SHIFT(to_unsigned, "sqshrun", 0);
        SHIFT(to_unsigned, "sqrshrun", 1);
    }
    /* 只有最高通道饱和。后续宽度不同的普通输入不能清除已有 QC。 */
    uint64_t flags;
    __asm__ volatile(".arch_extension simd\n"
                     "msr fpsr, xzr\n"
                     "movi v0.8h, #0\nmovi v1.4s, #0\n"
                     "mov w9, #256\nins v0.h[7], w9\n"
                     "uqxtn v2.8b, v0.8h\n"
                     "sqrshrun2 v2.8h, v1.4s, #1\n"
                     "mrs %0, fpsr\nstr q2, [%1]\nmsr fpsr, xzr"
                     : "=&r"(flags) : "r"(&out)
                     : "x9", "v0", "v1", "v2", "memory");
    errors |= !(flags & qc) || out.d[0] != UINT64_C(0xff00000000000000) || out.d[1];
    return 8 * rounds;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension simd\n"
                     "movi v0.8h, #128\nmovi v1.8h, #64\n"
                     "1: sqrshrun v2.8b, v0.8h, #3\n"
                     "sqrshrun2 v2.16b, v1.8h, #3\n"
                     "rshrn v3.4h, v0.4s, #8\n"
                     "rshrn2 v3.8h, v1.4s, #8\n"
                     "uqxtn v4.8b, v3.8h\n"
                     "sqxtn2 v4.16b, v0.8h\n"
                     "shrn v5.8b, v0.8h, #1\n"
                     "xtn2 v5.16b, v1.8h\n"
                     "eor v6.16b, v2.16b, v4.16b\n"
                     "eor v6.16b, v6.16b, v5.16b\n"
                     "subs %w0, %w0, #1\nb.ne 1b\nstr q6, [%1]"
                     : "+&r"(n) : "r"(&out)
                     : "v0", "v1", "v2", "v3", "v4", "v5", "v6", "cc", "memory");
    return out.d[0] ^ out.d[1];
}

int valid(uint64_t sum)
{
    return !errors && sum == UINT64_C(0x9898989898989898);
}
