/* SPDX-License-Identifier: MIT
 * EL1 SoftMMU reference for a shadow window: four 4 KiB sectors per page.
 */
#include <stdint.h>

#ifdef TCG_APPLE
enum { ram = 0x70000000, uart = 0x20010000 };
#else
enum { ram = 0x40000000, uart = 0x09000000 };
#endif
enum { page = 16384, pages = 512, sectors = 4 };
#ifdef TCG_ALTERNATE
enum { rounds = 512, accesses = 4 };
/* Keep the running sum on an identity-mapped page outside the alias window. */
static volatile uint64_t sum __attribute__((aligned(page)));
#else
enum { rounds = 1024, accesses = 2 };
#endif
enum { alias = 0x60000000, normal = (1 << 10) | (3 << 8) };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2048] __attribute__((aligned(page)));
static volatile uint8_t data[pages + 1][page] __attribute__((aligned(65536)));
static int ready;

static volatile uint64_t *word(uintptr_t base, unsigned i)
{
    return (volatile uint64_t *)(base + i * 4096);
}

uint64_t prepare(void)
{
    uint64_t ctl;
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    root[ram >> 25] = ram | normal | 1;
    root[uart >> 25] = (uart & ~0x1ffffff) | (1 << 10) | (1 << 2) | 1;
    root[alias >> 25] = (uintptr_t)leaf | 3;
    for (unsigned i = 0; i < pages; i++) {
        leaf[i] = (uintptr_t)data[i] | normal | 3;
    }
    for (unsigned i = 0; i < pages * sectors; i++) {
        *word((uintptr_t)data, i) = i;
    }
    leaf[0] = (uintptr_t)data[pages] | normal | 3;
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");

    /* Break before make: no stale read or write alias may survive TLBI. */
    for (unsigned i = 0; i < sectors; i++) {
        *word(alias, i) = 0xfeed + i;
    }
    leaf[0] = 0;
    __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                     :: "r"((uint64_t)alias >> 12) : "memory");
    leaf[0] = (uintptr_t)data[0] | normal | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
    ready = 1;
    for (unsigned i = 0; i < sectors; i++) {
        ready &= *word(alias, i) == i;
    }
    return (uint64_t)pages * sectors * rounds * accesses;
}

uint64_t workload(void)
{
#ifdef TCG_STORES_ONLY
    for (uint64_t r = 0; r < 2 * rounds; r++) {
        for (unsigned i = 0; i < pages * sectors; i++) {
            *word(alias, i) = (r << 32) | i;
        }
    }
    return *word(alias, pages * sectors - 1);
#else
#ifndef TCG_ALTERNATE
    uint64_t sum = 0;
#endif
    for (unsigned r = 0; r < rounds; r++) {
        for (unsigned i = 0; i < pages * sectors; i++) {
            volatile uint64_t *p = word(alias, i);
            uint64_t value = *p;
            *p = value + 1;
            sum += value;
        }
    }
    return sum;
#endif
}

int valid(uint64_t result)
{
    uint64_t count = pages * sectors;
    for (unsigned i = 0; i < sectors; i++) {
        if (*word((uintptr_t)data[pages], i) != 0xfeed + i) {
            return 0;
        }
    }
#ifdef TCG_STORES_ONLY
    uint64_t last = (uint64_t)(2 * rounds - 1) << 32;
    for (unsigned i = 0; i < count; i++) {
        if (*word((uintptr_t)data, i) != (last | i)) {
            return 0;
        }
    }
    return ready && result == (last | (count - 1));
#else
    for (unsigned i = 0; i < count; i++) {
        if (*word((uintptr_t)data, i) != i + rounds) {
            return 0;
        }
    }
    return ready && result == count * rounds * (count + rounds - 2) / 2;
#endif
}
