/* SPDX-License-Identifier: MIT
 * Alternate sparse and dense EL1 refills. Check each VA after a full
 * invalidation, including two pages competing for a single direct slot.
 */
#include <stdint.h>

enum { page = 16384, base = 0x60000000, ram = 0x70000000, uart = 0x20000000,
       phys = 0x72000000, normal = (1 << 10) | (3 << 8), rounds = 2048 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2048] __attribute__((aligned(page)));
static uint64_t errors;

static unsigned slot(unsigned i)
{
    return 128 + (i == 1 ? 1024 : i);
}

static volatile uint64_t *word(unsigned i)
{
    return (volatile uint64_t *)(uintptr_t)(base + slot(i) * page);
}

static void flush(void)
{
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
}

uint64_t prepare(void)
{
    uint64_t ctl;
    root[ram >> 25] = ram | normal | 1;
    root[phys >> 25] = phys | normal | 1;
    root[uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    root[base >> 25] = (uintptr_t)leaf | 3;
    for (unsigned i = 0; i < 64; i++) {
        *(volatile uint64_t *)(uintptr_t)(phys + i * page) = i + 1;
    }
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
    return rounds;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (unsigned r = 0; r < rounds; r++) {
        unsigned n = 1 + (r % 32);
        unsigned bank = (r & 1) * 32;
        for (unsigned i = 0; i < n; i++) {
            leaf[slot(i)] = (phys + (bank + i) * page) | normal | 3;
        }
        __asm__ volatile("dsb ishst; isb" ::: "memory");
        for (unsigned i = 0; i < n; i++) {
            uint64_t v = *word(i);
            errors |= v ^ (bank + i + 1);
            sum += v;
        }
        if (n > 1) {
            /* Empty the direct slot then bring the other page back from
             * the victim table without a page walk. */
            __asm__ volatile("dsb ishst; tlbi vaae1, %0; dsb ish; isb"
                             :: "r"((uintptr_t)word(1) >> 12) : "memory");
            errors |= *word(0) ^ (bank + 1);
        }
        for (unsigned i = 0; i < n; i++) {
            leaf[slot(i)] = 0;
        }
        flush();
    }
    return sum;
}

int valid(uint64_t result)
{
    /* The first execution write-protects both aliases. A later store
     * through the data VA must invalidate the old translated code. */
    leaf[slot(0)] = phys | normal | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
    unsigned (*run)(void) = (void *)(uintptr_t)phys;
    for (unsigned v = 1; v <= 4; v++) {
        *word(0) = UINT64_C(0xd65f03c052800000) | (v << 5);
        __asm__ volatile("dsb ish; isb" ::: "memory");
        errors |= run() ^ v;
    }
    uint64_t expected = 0;
    for (unsigned i = 1; i <= 32; i++) {
        expected += i * (i + 1) / 2 + (i % 2 ? 0 : 32 * i);
    }
    return !errors && result == expected * (rounds / 32);
}
