/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { rounds = 50000 };
static volatile uint64_t slots[4] __attribute__((aligned(16384)));
static const uint64_t seed = 0x5932fe4180da35c7ull;
static const uint64_t set = 0x89ab45efcb712ad8ull;
static const uint64_t clear = 0x03176c25deba9031ull;
static const uint64_t flip = 0xd0079735bc34829eull;
static uint64_t errors;

/* Check both returned values and write widths, including zero-register
 * destinations. The top bytes of each narrow slot must never change. */
#define STEP(n, suffix, reg, mask) do {                                     \
    volatile uint64_t *p = &slots[n];                                       \
    uint64_t a, b, c;                                                       \
    *p = seed;                                                              \
    __asm__ volatile("ldsetal" suffix " %" reg "3, %" reg "0, [%6]\n"      \
                     "ldclr" suffix " %" reg "4, %" reg "1, [%6]\n"        \
                     "ldeorl" suffix " %" reg "5, %" reg "2, [%6]\n"       \
                     : "=&r"(a), "=&r"(b), "=&r"(c)                         \
                     : "r"(set), "r"(clear), "r"(flip), "r"(p) : "memory"); \
    uint64_t changed = (seed | set) & ~clear;                               \
    bad |= (a ^ (seed & mask)) | (b ^ ((seed | set) & mask));               \
    bad |= (c ^ (changed & mask));                                          \
    bad |= *p ^ (((changed ^ flip) & mask) | (seed & ~(uint64_t)mask));     \
    __asm__ volatile("steor" suffix " %" reg "0, [%3]\n"                    \
                     "stsetl" suffix " %" reg "1, [%3]\n"                   \
                     "stclr" suffix " %" reg "2, [%3]\n"                    \
                     :: "r"(flip), "r"(clear), "r"(set), "r"(p) : "memory");\
    bad |= *p ^ (((changed | clear) & ~set & mask) | (seed & ~(uint64_t)mask)); \
} while (0)

static uint64_t step(void)
{
    uint64_t bad = 0;
    STEP(0, "b", "w", UINT8_MAX);
    STEP(1, "h", "w", UINT16_MAX);
    STEP(2, "", "w", UINT32_MAX);
    STEP(3, "", "x", UINT64_MAX);
    return bad;
}

uint64_t prepare(void)
{
    errors = step();
    return 24 * rounds;
}

uint64_t workload(void)
{
    for (unsigned i = 0; i < rounds; i++) {
        errors |= step();
    }
    return slots[0] ^ slots[1] ^ slots[2] ^ slots[3];
}

int valid(uint64_t result)
{
    return !errors;
}
