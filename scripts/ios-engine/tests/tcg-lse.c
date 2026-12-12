/* SPDX-License-Identifier: MIT */
#include <stdint.h>

#define SEED UINT64_C(0x80000000ffffffd0)
enum { rounds = 1000000 };

/* Distinct pages force both widths through the helper after each TLBI. */
static volatile uint64_t wide __attribute__((aligned(16384))) = SEED;
static volatile struct {
    uint32_t value;
    uint32_t guard;
} narrow __attribute__((aligned(16384))) = { (uint32_t)SEED, 0x31415926 };
static int warmed;

static inline void flush(void)
{
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
}

static inline uint64_t mismatch(uint64_t x, uint64_t a, uint64_t b)
{
    /* Read the full X register even for W operations to check zero extension. */
    return (a ^ x) | (b ^ (uint32_t)x);
}

static inline __attribute__((always_inline)) uint64_t step(uint64_t x, int cold)
{
    uint64_t a, b, errors;
    if (cold) {
        flush();
    }
    __asm__ volatile("ldaddal %2, %0, [%3]; ldadd %w2, %w1, [%4]"
                     : "=&r"(a), "=&r"(b)
                     : "r"(3ull), "r"(&wide), "r"(&narrow.value) : "memory");
    errors = mismatch(x, a, b);

    if (cold) {
        flush();
    }
    a = b = x + 3;
    __asm__ volatile("casal %0, %2, [%3]; cas %w1, %w2, [%4]"
                     : "+&r"(a), "+&r"(b)
                     : "r"(x + 7), "r"(&wide), "r"(&narrow.value) : "memory");
    errors |= mismatch(x + 3, a, b);

    /* Retrying the old comparison must fail without replacing x + 7. */
    if (cold) {
        flush();
    }
    __asm__ volatile("cas %0, xzr, [%2]; casal %w1, wzr, [%3]"
                     : "+&r"(a), "+&r"(b)
                     : "r"(&wide), "r"(&narrow.value) : "memory");
    errors |= mismatch(x + 7, a, b);

    if (cold) {
        flush();
    }
    __asm__ volatile("swp %2, %0, [%3]; swpal %w2, %w1, [%4]"
                     : "=&r"(a), "=&r"(b)
                     : "r"(x + 11), "r"(&wide), "r"(&narrow.value) : "memory");
    return errors | mismatch(x + 7, a, b);
}

static __attribute__((noinline)) uint64_t run(uint64_t x, unsigned count)
{
    uint64_t errors = 0;
    for (unsigned i = 0; i < count; i++, x += 11) {
        errors |= step(x, 0);
    }
    return errors ? 0 : x;
}

uint64_t prepare(void)
{
    warmed = !step(SEED, 1) && run(SEED + 11, 1) == SEED + 22;
    return 8 * rounds;
}

uint64_t workload(void)
{
    return run(SEED + 22, rounds);
}

int valid(uint64_t result)
{
    return warmed && result == SEED + 22 + 11 * rounds &&
           !mismatch(result, wide, narrow.value) && narrow.guard == 0x31415926;
}
