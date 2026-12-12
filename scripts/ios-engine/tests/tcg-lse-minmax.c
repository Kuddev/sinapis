/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { rounds = 40000 };
static volatile uint64_t slots[4] __attribute__((aligned(16384)));
static uint64_t errors;

/* Keep nonzero bits above the operand width in both the source register
 * and memory. Check the old value and the entire slot after each RMW. */
#define CHECK(op, suffix, reg, type, relation) do {                          \
    uint64_t old;                                                           \
    *p = seed;                                                              \
    __asm__ volatile(op suffix " %" reg "1, %" reg "0, [%2]"               \
                     : "=r"(old) : "r"(source), "r"(p) : "memory");         \
    uint64_t next = (type)source relation (type)seed ? source : seed;      \
    bad |= old ^ (seed & mask);                                            \
    bad |= *p ^ ((seed & ~mask) | (next & mask));                          \
} while (0)

#define WIDTH(n, suffix, reg, bits) do {                                    \
    volatile uint64_t *p = &slots[n];                                      \
    uint64_t mask = UINT##bits##_MAX;                                      \
    CHECK("ldsminal", suffix, reg, int##bits##_t, <);                        \
    CHECK("ldsmaxa", suffix, reg, int##bits##_t, >);                         \
    CHECK("lduminl", suffix, reg, uint##bits##_t, <);                        \
    CHECK("ldumax", suffix, reg, uint##bits##_t, >);                         \
    __asm__ volatile("stsminl" suffix " %" reg "0, [%1]"                    \
                     :: "r"(source), "r"(p) : "memory");                    \
    uint64_t high = (source & mask) > (seed & mask) ? source : seed;       \
    uint64_t last = (int##bits##_t)source < (int##bits##_t)high ?          \
                    source : high;                                         \
    bad |= *p ^ ((seed & ~mask) | (last & mask));                           \
} while (0)

static uint64_t step(uint64_t seed, uint64_t source)
{
    uint64_t bad = 0;
    WIDTH(0, "b", "w", 8);
    WIDTH(1, "h", "w", 16);
    WIDTH(2, "", "w", 32);
    WIDTH(3, "", "x", 64);
    return bad;
}

uint64_t prepare(void)
{
    errors = step(0x8080808080808080ull, 0x7f7f7f7f7f7f7f7full);
    errors |= step(0, UINT64_MAX);
    errors |= step(UINT64_MAX, UINT64_MAX);
    return rounds * 20;
}

uint64_t workload(void)
{
    uint64_t value = 0x815b09abd1f22a63ull;
    for (unsigned i = 0; i < rounds; i++) {
        uint64_t next = value * 6364136223846793005ull + 1;
        errors |= step(value, next);
        value = next;
    }
    return slots[0] ^ slots[1] ^ slots[2] ^ slots[3];
}

int valid(uint64_t result)
{
    return !errors;
}
