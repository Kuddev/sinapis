/* SPDX-License-Identifier: MIT */
/* Compare instructions against byte operations compiled with -mgeneral-regs-only. */
#include <stdint.h>

enum { rounds = 1 << 18 };
static _Alignas(16) uint8_t table[64], index_bytes[16], result[16], expected[16];
static unsigned errors;

#define LOAD_TABLE ".arch_extension simd\n" \
                   "ldp q31, q0, [%[src]]\n" \
                   "ldp q1, q2, [%[src], #32]\n" \
                   "ldr q3, [%[idx]]\n"
#define ROW1 "{v31.16b}"
#define ROW2 "{v31.16b, v0.16b}"
#define ROW3 "{v31.16b, v0.16b, v1.16b}"
#define ROW4 "{v31.16b, v0.16b, v1.16b, v2.16b}"

static void check(unsigned bytes, unsigned count, const uint8_t *fallback)
{
    for (unsigned i = 0; i < 16; i++) {
        unsigned k = index_bytes[i];
        uint8_t want = 0;
        if (i < bytes) {
            if (k < count * 16) {
                want = table[k];
            } else if (fallback) {
                want = fallback[i];
            }
        }
        errors |= result[i] ^ want;
    }
}

/* Overwrite the first table register or the indices. Multi-row tables wrap
 * across V31. For 8B results the upper eight bytes must always be zero. */
#define LOOKUP(OP, N, SIZE, DEST, FALLBACK) do { \
    __asm__ volatile(LOAD_TABLE \
                     #OP " v" #DEST "." #SIZE "b, " ROW##N ", v3." #SIZE "b\n" \
                     "str q" #DEST ", [%2]" \
                     :: [src] "r"(table), [idx] "r"(index_bytes), "r"(result) \
                     : "v31", "v0", "v1", "v2", "v3", "memory"); \
    check(SIZE, N, FALLBACK); \
} while (0)

#define CHECK_ROWS(N) do { \
    LOOKUP(tbl, N, 8, 31, 0); \
    LOOKUP(tbl, N, 16, 3, 0); \
    LOOKUP(tbx, N, 8, 3, index_bytes); \
    LOOKUP(tbx, N, 16, 31, table); \
} while (0)

#define CHECK_EXT(K) do { \
    __asm__ volatile(".arch_extension simd\n" \
                     "ldp q0, q1, [%0]\n" \
                     "ext v1.16b, v0.16b, v1.16b, #" #K "\n" \
                     "str q1, [%1]" \
                     :: "r"(table), "r"(result) : "v0", "v1", "memory"); \
    for (unsigned j = 0; j < 16; j++) { \
        errors |= result[j] ^ table[j + K]; \
    } \
} while (0)

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    for (unsigned i = 0; i < 64; i++) {
        table[i] = i * 37 + 7;
    }
    for (unsigned i = 0; i < 256; i += 8) {
        for (unsigned j = 0; j < 16; j++) {
            index_bytes[j] = (i + j) * 73;
        }
        CHECK_ROWS(1);
        CHECK_ROWS(2);
        CHECK_ROWS(3);
        CHECK_ROWS(4);
    }
    CHECK_EXT(0);  CHECK_EXT(1);  CHECK_EXT(2);  CHECK_EXT(3);
    CHECK_EXT(4);  CHECK_EXT(5);  CHECK_EXT(6);  CHECK_EXT(7);
    CHECK_EXT(8);  CHECK_EXT(9);  CHECK_EXT(10); CHECK_EXT(11);
    CHECK_EXT(12); CHECK_EXT(13); CHECK_EXT(14); CHECK_EXT(15);

    for (unsigned i = 0; i < 16; i++) {
        index_bytes[i] = i * 11;
        unsigned k = index_bytes[i];
        expected[i] = k < 64 ? table[k] : table[15 - i];
    }
    return 3 * rounds;
}

uint64_t workload(void)
{
    static _Alignas(16) const uint8_t reverse[16] = {
        15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1, 0
    };
    unsigned n = rounds;
    __asm__ volatile(LOAD_TABLE
                     "ldr q4, [%3]\n"
                     "1: tbl v5.16b, " ROW1 ", v4.16b\n"
                     "tbx v5.16b, " ROW4 ", v3.16b\n"
                     "ext v5.16b, v5.16b, v5.16b, #7\n"
                     "subs %w0, %w0, #1\n"
                     "b.ne 1b\n"
                     "str q5, [%4]"
                     : "+&r"(n)
                     : [src] "r"(table), [idx] "r"(index_bytes),
                       "r"(reverse), "r"(result)
                     : "v31", "v0", "v1", "v2", "v3", "v4", "v5", "cc", "memory");
    uint64_t sum = 0;
    for (unsigned i = 0; i < 16; i++) {
        sum = sum * 257 + result[i];
    }
    return sum;
}

int valid(uint64_t sum)
{
    uint64_t reference = 0;
    for (unsigned i = 0; i < 16; i++) {
        uint8_t want = expected[(i + 7) & 15];
        errors |= result[i] ^ want;
        reference = reference * 257 + want;
    }
    return !errors && sum == reference;
}
