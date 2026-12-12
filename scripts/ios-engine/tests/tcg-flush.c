/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { rounds = 100000 };
static volatile uint64_t value;

static uint64_t now(void)
{
    uint64_t t;
    __asm__ volatile("mrs %0, cntvct_el0" : "=r"(t));
    return t;
}

uint64_t prepare(void)
{
    uint64_t hz;
    __asm__ volatile("mrs %0, cntfrq_el0" : "=r"(hz));
    value = 1;
    /* Expire the low-utilization resize window before measuring the floor. */
    uint64_t start = now();
    while (now() - start < hz / 8) {}
    __asm__ volatile("tlbi vmalle1; dsb ish; isb" ::: "memory");
    return rounds;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (unsigned i = 0; i < rounds; i++) {
        sum += value;
        __asm__ volatile("tlbi vmalle1; dsb ish; isb" ::: "memory");
    }
    return sum;
}

int valid(uint64_t result)
{
    return result == rounds;
}
