/* SPDX-License-Identifier: MIT */
/* Check every AdvSIMD ZIP, UZP and TRN arrangement against scalar bytes. */
#include <stdint.h>

enum { rounds = 1 << 17 };
enum operation { ZIP, UZP, TRN };
static _Alignas(16) uint8_t source[32], result[32];
static unsigned errors;

static void check(enum operation op, unsigned count, unsigned width, unsigned part)
{
    const unsigned bytes = count * width;
    for (unsigned pair = 0; pair < count / 2; pair++) {
        for (unsigned side = 0; side < 2; side++) {
            unsigned in = op == ZIP ? part * count / 2 + pair : 2 * pair + part;
            unsigned out = op == UZP ? side * count / 2 + pair : 2 * pair + side;
            for (unsigned k = 0; k < width; k++) {
                errors |= source[16 * side + width * in + k] ^
                          result[width * out + k];
            }
        }
    }
    for (unsigned k = bytes; k < 16; k++) {
        errors |= result[k];
    }
}

#define RUN(OP, KIND, PART, DST, COUNT, FMT, WIDTH) do { \
    __asm__ volatile(".arch_extension simd\n" \
                     "ldp q0, q1, [%0]\n" \
                     #OP " v" #DST "." #FMT ", v0." #FMT ", v1." #FMT "\n" \
                     "str q" #DST ", [%1]" \
                     :: "r"(source), "r"(result) : "v0", "v1", "memory"); \
    check(KIND, COUNT, WIDTH, PART); \
} while (0)

#define CHECK_SHAPE(COUNT, FMT, WIDTH) do { \
    RUN(zip1, ZIP, 0, 0, COUNT, FMT, WIDTH); \
    RUN(zip2, ZIP, 1, 1, COUNT, FMT, WIDTH); \
    RUN(uzp1, UZP, 0, 1, COUNT, FMT, WIDTH); \
    RUN(uzp2, UZP, 1, 0, COUNT, FMT, WIDTH); \
    RUN(trn1, TRN, 0, 0, COUNT, FMT, WIDTH); \
    RUN(trn2, TRN, 1, 1, COUNT, FMT, WIDTH); \
} while (0)

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    for (unsigned pass = 0; pass < 8; pass++) {
        /* Every byte value appears, including both saturation boundaries. */
        for (unsigned i = 0; i < 32; i++) {
            source[i] = (pass * 32 + i) * 73;
        }
        CHECK_SHAPE(8, 8b, 1);
        CHECK_SHAPE(4, 4h, 2);
        CHECK_SHAPE(2, 2s, 4);
        CHECK_SHAPE(16, 16b, 1);
        CHECK_SHAPE(8, 8h, 2);
        CHECK_SHAPE(4, 4s, 4);
        CHECK_SHAPE(2, 2d, 8);
    }
    return rounds * 6;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension simd\n"
                     "ldp q0, q1, [%1]\n"
                     "1: zip1 v2.16b, v0.16b, v1.16b\n"
                     "zip2 v3.16b, v0.16b, v1.16b\n"
                     "uzp1 v4.16b, v2.16b, v3.16b\n"
                     "uzp2 v5.16b, v2.16b, v3.16b\n"
                     "trn1 v0.8h, v4.8h, v5.8h\n"
                     "trn2 v1.8h, v4.8h, v5.8h\n"
                     "subs %w0, %w0, #1\n"
                     "b.ne 1b\n"
                     "stp q0, q1, [%2]"
                     : "+&r"(n) : "r"(source), "r"(result)
                     : "v0", "v1", "v2", "v3", "v4", "v5", "cc", "memory");
    uint64_t sum = 0;
    for (unsigned i = 0; i < 32; i++) {
        sum = sum * 257 + result[i];
    }
    return sum;
}

int valid(uint64_t sum)
{
    /* ZIP followed by UZP is identity. A pair of transposes cancels. */
    uint64_t reference = 0;
    for (unsigned i = 0; i < 32; i++) {
        errors |= result[i] ^ source[i];
        reference = reference * 257 + source[i];
    }
    return !errors && sum == reference;
}
