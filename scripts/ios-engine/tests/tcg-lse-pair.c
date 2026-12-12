/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { rounds = 1 << 19 };
#define SEED UINT64_C(0xfffffffffffffffe)
#define GUARD UINT64_C(0x8d98aab705f367c1)

static volatile struct {
    uint64_t before[2], lo, hi, after[2];
} slot __attribute__((aligned(16384))) = {
    { GUARD, ~GUARD }, SEED, ~SEED, { ~GUARD, GUARD }
};
static uint64_t errors;

/* CASP needs consecutive even/odd register pairs. Report both halves of
 * the old value, even on failure in just one half of the comparison. */
static inline uint64_t cas(uint64_t lo, uint64_t hi, uint64_t value,
                           uint64_t expected)
{
    register uint64_t a __asm__("x0") = lo;
    register uint64_t b __asm__("x1") = hi;
    register uint64_t c __asm__("x2") = value;
    register uint64_t d __asm__("x3") = ~value;
    __asm__ volatile("caspal %0, %1, %2, %3, [%4]"
                     : "+&r"(a), "+&r"(b)
                     : "r"(c), "r"(d), "r"(&slot.lo) : "memory");
    return (a ^ expected) | (b ^ ~expected);
}

static inline void flush(void)
{
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
}

uint64_t prepare(void)
{
    flush();
    errors = cas(SEED, ~SEED, SEED + 1, SEED);
    flush();
    errors |= cas(SEED, ~(SEED + 1), 17, SEED + 1);
    flush();
    errors |= cas(SEED + 1, ~SEED, 19, SEED + 1);

    uint64_t lo, hi;
    uint32_t failed;
    __asm__ volatile("ldaxp %0, %1, [%3]; stlxp %w2, %4, %5, [%3]"
                     : "=&r"(lo), "=&r"(hi), "=&r"(failed)
                     : "r"(&slot.lo), "r"(SEED), "r"(~SEED) : "memory");
    errors |= failed | (lo ^ (SEED + 1)) | (hi ^ ~(SEED + 1));
    return 3 * rounds;
}

uint64_t workload(void)
{
    uint64_t bad = 0;
    for (unsigned i = 0; i < rounds; i++) {
        uint64_t x = SEED + i;
        bad |= cas(x, ~x, x + 1, x);
        bad |= cas(x, ~(x + 1), 17, x + 1);
        bad |= cas(x + 1, ~x, 19, x + 1);
    }
    errors |= bad;
    return slot.lo;
}

int valid(uint64_t result)
{
    return !errors && result == SEED + rounds && slot.hi == ~result &&
           slot.before[0] == GUARD && slot.before[1] == ~GUARD &&
           slot.after[0] == ~GUARD && slot.after[1] == GUARD;
}
