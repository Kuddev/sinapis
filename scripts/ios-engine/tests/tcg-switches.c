/* SPDX-License-Identifier: MIT */
#include <stdint.h>

/* Direct branches between distinct 16 KiB pages, one counter read per lap. */
__asm__(".pushsection .text.laps,\"ax\"\n"
        ".balign 16384\n"
        "laps: mov x1, #0; b 2f\n"
        "1: add x1, x1, #1; subs x0, x0, #1; b.ne 2f; mov x0, x1; ret\n"
        ".balign 16384\n"
        "2: mrs x2, cntvct_el0; b 1b\n"
        ".popsection");
extern uint64_t laps(uint64_t n);

static volatile uint32_t pages[128][4096] __attribute__((aligned(16384)));
enum { rounds = 2000, count = 512 };

uint64_t prepare(void)
{
    /* TG0 must match the granule in RVAE1IS even with the MMU off. */
    __asm__ volatile("msr tcr_el1, %0; isb" ::
                     "r"(16ull | (2ull << 14) | (16ull << 16)) : "memory");
    for (unsigned i = 0; i < 128; i++) {
        pages[i][0] = i;
    }
    laps(count);
    return rounds * count;
}

uint64_t workload(void)
{
    uint64_t total = 0;
    for (unsigned i = 0; i < rounds; i++) {
        total += laps(count);
        for (unsigned j = 0; j < 128; j++) {
            total += pages[j][0];
        }
        /* RVAE1IS: two 16 KiB pages, followed by the completion barrier. */
        uint64_t range = (2ull << 46) | ((uintptr_t)pages >> 14);
        __asm__ volatile("dsb ishst; sys #0, c8, c2, #1, %0; dsb ish; isb"
                         :: "r"(range) : "memory");
    }
    return total;
}

int valid(uint64_t result)
{
    return result == rounds * (count + 127 * 64);
}
