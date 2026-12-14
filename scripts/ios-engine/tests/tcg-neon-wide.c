/* SPDX-License-Identifier: MIT */
/* AArch64 widening integer operations, including overlapping inputs. */
#include <stdint.h>

enum operation { ADDL, SUBL, ADDW, SUBW, MULL, MLAL, MLSL, ABDL, ABAL };
enum { rounds = 1 << 17 };
typedef union {
    uint8_t b[16];
    uint16_t h[8];
    uint32_t s[4];
} vector;

static _Alignas(16) vector input[3], output[3];
static unsigned errors;

static int narrow(const vector *v, int i, int bits, int sign)
{
    if (bits == 8) {
        return sign ? (int8_t)v->b[i] : v->b[i];
    }
    return sign ? (int16_t)v->h[i] : v->h[i];
}

static uint32_t wide(const vector *v, int i, int bits)
{
    return bits == 8 ? v->h[i] : v->s[i];
}

static __attribute__((noinline)) void check(enum operation op, int bits, int sign,
                                            int top, int index, int dst)
{
    int lanes = 64 / bits;
    for (int i = 0; i < lanes; i++) {
        int j = i + top * lanes;
        int64_t a = narrow(input, j, bits, sign);
        int64_t b = narrow(input + 1, index < 0 ? j : index, bits, sign);
        int64_t acc = wide(input + dst, i, bits);
        int64_t diff = a < b ? b - a : a - b;
        int64_t expected;
        switch (op) {
        case ADDL: expected = a + b; break;
        case SUBL: expected = a - b; break;
        case ADDW: expected = wide(input, i, bits) + b; break;
        case SUBW: expected = wide(input, i, bits) - b; break;
        case MULL: expected = a * b; break;
        case MLAL: expected = acc + a * b; break;
        case MLSL: expected = acc - a * b; break;
        case ABDL: expected = diff; break;
        case ABAL: expected = acc + diff; break;
        default: __builtin_unreachable();
        }
        errors |= wide(output + dst, i, bits) ^
                  (bits == 8 ? (uint16_t)expected : (uint32_t)expected);
    }
}

#define RUN(OP, NAME, WIDTH, SIGN, TOP, IDX, SUFFIX) do { \
    __asm__ volatile(".arch_extension simd\n" \
                     "ldp q0, q1, [%0]\n" \
                     "ldr q2, [%0, #32]\n" \
                     NAME " v2." SUFFIX "\n" \
                     NAME " v0." SUFFIX "\n" \
                     "str q0, [%1]\n" \
                     "ldr q0, [%0]\n" \
                     NAME " v1." SUFFIX "\n" \
                     "str q1, [%1, #16]\n" \
                     "str q2, [%1, #32]\n" \
                     :: "r"(input), "r"(output) : "v0", "v1", "v2", "memory"); \
    for (int d = 0; d < 3; d++) { \
        check(OP, WIDTH, SIGN, TOP, IDX, d); \
    } \
} while (0)

#define BOTH(OP, NAME, WIDTH, TOP, IDX, SUFFIX) do { \
    RUN(OP, "s" NAME, WIDTH, 1, TOP, IDX, SUFFIX); \
    RUN(OP, "u" NAME, WIDTH, 0, TOP, IDX, SUFFIX); \
} while (0)

#define LONG(OP, NAME) do { \
    BOTH(OP, NAME,     8, 0, -1, "8h, v0.8b, v1.8b"); \
    BOTH(OP, NAME "2", 8, 1, -1, "8h, v0.16b, v1.16b"); \
    BOTH(OP, NAME,     16, 0, -1, "4s, v0.4h, v1.4h"); \
    BOTH(OP, NAME "2", 16, 1, -1, "4s, v0.8h, v1.8h"); \
} while (0)

#define WIDE(OP, NAME) do { \
    BOTH(OP, NAME,     8, 0, -1, "8h, v0.8h, v1.8b"); \
    BOTH(OP, NAME "2", 8, 1, -1, "8h, v0.8h, v1.16b"); \
    BOTH(OP, NAME,     16, 0, -1, "4s, v0.4s, v1.4h"); \
    BOTH(OP, NAME "2", 16, 1, -1, "4s, v0.4s, v1.8h"); \
} while (0)

#define LANE(OP, NAME, I) do { \
    BOTH(OP, NAME,     16, 0, I, "4s, v0.4h, v1.h[" #I "]"); \
    BOTH(OP, NAME "2", 16, 1, I, "4s, v0.8h, v1.h[" #I "]"); \
} while (0)

#define LANES(I) do { \
    LANE(MULL, "mull", I); \
    LANE(MLAL, "mlal", I); \
    LANE(MLSL, "mlsl", I); \
} while (0)

uint64_t prepare(void)
{
#ifndef __linux__
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
#endif
    static const uint16_t edges[] = { 0, 1, 0x7f80, 0x7fff, 0x8000, 0xff00, 0xffff, 0x80ff };
    uint32_t state = 42;
    for (int seed = 0; seed < 64; seed++) {
        for (int n = 0; n < 3; n++) {
            for (int j = 0; j < 8; j++) {
                state = state * 1664525u + 1013904223u;
                input[n].h[j] = seed < 8 ? edges[(j + n * seed) & 7] : state >> 16;
            }
        }
        LONG(ADDL, "addl");
        LONG(SUBL, "subl");
        LONG(MULL, "mull");
        LONG(MLAL, "mlal");
        LONG(MLSL, "mlsl");
        LONG(ABDL, "abdl");
        LONG(ABAL, "abal");
        WIDE(ADDW, "addw");
        WIDE(SUBW, "subw");
        LANES(0); LANES(1); LANES(2); LANES(3);
        LANES(4); LANES(5); LANES(6); LANES(7);
    }
    return 12 * rounds;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension simd\n"
                     "ldp q0, q1, [%1]\n"
                     "ldr q2, [%1, #32]\n"
                     "1: umull v3.8h, v0.8b, v1.8b\n"
                     "umlal2 v3.8h, v0.16b, v2.16b\n"
                     "uabal v3.8h, v1.8b, v2.8b\n"
                     "smlsl v3.8h, v0.8b, v2.8b\n"
                     "saddl2 v4.8h, v2.16b, v1.16b\n"
                     "usubw v4.8h, v4.8h, v0.8b\n"
                     "smull v0.4s, v3.4h, v4.h[7]\n"
                     "smlal2 v0.4s, v3.8h, v4.h[0]\n"
                     "saddw v1.4s, v0.4s, v4.4h\n"
                     "sabal2 v1.4s, v3.8h, v4.8h\n"
                     "usubl v2.4s, v1.4h, v3.4h\n"
                     "umlal2 v2.4s, v4.8h, v1.8h\n"
                     "subs %w0, %w0, #1\n"
                     "b.ne 1b\n"
                     "stp q0, q1, [%2]\n"
                     "str q2, [%2, #32]"
                     : "+&r"(n) : "r"(input), "r"(output)
                     : "v0", "v1", "v2", "v3", "v4", "cc", "memory");
    uint64_t sum = 0;
    for (int i = 0; i < 3; i++) {
        for (int j = 0; j < 4; j++) {
            sum = sum * 257 + output[i].s[j];
        }
    }
    return sum;
}

int valid(uint64_t sum)
{
    return !errors && sum == UINT64_C(11490767577682400775);
}
