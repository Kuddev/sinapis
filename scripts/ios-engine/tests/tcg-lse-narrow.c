/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { rounds = 100000, seed = 0xfff9 };

/* Force cold lookups on independent pages; watch both sides of each value. */
static volatile uint8_t bytes[3] __attribute__((aligned(16384))) =
    { 0x5a, seed & 0xff, 0xc3 };
static volatile uint16_t words[3] __attribute__((aligned(16384))) =
    { 0x3ca5, seed, 0x81fe };
static uint64_t errors;

static inline void cold_lookup(int cold)
{
    if (cold) {
        __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    }
}

static inline uint64_t check(uint64_t x, uint64_t a, uint64_t b)
{
    return (a ^ (uint8_t)x) | (b ^ (uint16_t)x);
}

static inline __attribute__((always_inline)) uint64_t step(uint64_t x, int cold)
{
    /* Non-zero upper bits catch partial-register writes to AL and AX. */
    uint64_t a, b, bad;
    cold_lookup(cold);
    __asm__ volatile("ldaddalb %w2, %w0, [%3]; ldaddh %w2, %w1, [%4]"
                     : "=&r"(a), "=&r"(b)
                     : "r"(0xdead0003u), "r"(&bytes[1]), "r"(&words[1]) : "memory");
    bad = check(x, a, b);

    cold_lookup(cold);
    a = b = (x + 3) | 0xd00d0000u;
    __asm__ volatile("casb %w0, %w2, [%3]; casalh %w1, %w2, [%4]"
                     : "+&r"(a), "+&r"(b)
                     : "r"(x + 7), "r"(&bytes[1]), "r"(&words[1]) : "memory");
    bad |= check(x + 3, a, b);

    cold_lookup(cold);
    __asm__ volatile("casalb %w0, wzr, [%2]; cash %w1, wzr, [%3]"
                     : "+&r"(a), "+&r"(b)
                     : "r"(&bytes[1]), "r"(&words[1]) : "memory");
    bad |= check(x + 7, a, b);

    cold_lookup(cold);
    __asm__ volatile("swpb %w2, %w0, [%3]; swpalh %w2, %w1, [%4]"
                     : "=&r"(a), "=&r"(b)
                     : "r"((x + 11) | 0xbabe0000u), "r"(&bytes[1]), "r"(&words[1]) : "memory");
    return bad | check(x + 7, a, b);
}

uint64_t prepare(void)
{
    errors = step(seed, 1);
    errors |= step(seed + 11, 0);
    return 8 * rounds;
}

uint64_t workload(void)
{
    uint64_t x = seed + 22;
    for (unsigned i = 0; i < rounds; i++, x += 11) {
        errors |= step(x, 0);
    }
    return x;
}

int valid(uint64_t result)
{
    return !errors && result == seed + 22 + 11 * rounds &&
           !check(result, bytes[1], words[1]) &&
           bytes[0] == 0x5a && bytes[2] == 0xc3 &&
           words[0] == 0x3ca5 && words[2] == 0x81fe;
}
