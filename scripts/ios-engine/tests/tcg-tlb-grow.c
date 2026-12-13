/* SPDX-License-Identifier: MIT
 * Grow the EL1 TLB through repeated conflicts, then replace a subset of
 * the translations that used to compete for the same direct slots.
 */
#include <stdint.h>

enum { page = 16384, pages = 5120, rounds = 12, base = 0x60000000,
       ram = 0x70000000, phys = 0x72000000, uart = 0x20000000,
       normal = (1 << 10) | (3 << 8), ro = 1 << 7 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[3 * 2048] __attribute__((aligned(page)));
static uint64_t errors;

static volatile uint64_t *word(unsigned i)
{
    return (volatile uint64_t *)(uintptr_t)(base + i * page);
}

static void change(unsigned i, unsigned target, unsigned flags)
{
    leaf[i] = 0;
    __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                     :: "r"((uintptr_t)word(i) >> 12) : "memory");
    leaf[i] = (phys + target * page) | normal | flags | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
}

uint64_t prepare(void)
{
    uint64_t ctl;
    root[ram >> 25] = ram | normal | 1;
    root[uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    for (unsigned i = 0; i < 3; i++) {
        root[(base >> 25) + i] = (uintptr_t)&leaf[i * 2048] | 3;
    }
    for (unsigned i = 0; i < pages; i++) {
        leaf[i] = (phys + i * page) | normal | 3;
    }
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
    for (unsigned i = 0; i < pages; i++) {
        *word(i) = i + 1;
    }
    return pages * rounds;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (unsigned r = 0; r < rounds; r++) {
        for (unsigned j = 0; j < pages; j++) {
            unsigned i = j * 2051 % pages;
            volatile uint64_t *p = word(i);
            uint64_t v = *p;
            errors |= v ^ (i + r + 1);
            *p = v + 1;
            sum += v;
        }
    }
    return sum;
}

int valid(uint64_t result)
{
    for (unsigned i = 0; i < pages; i += 16) {
        change(i, (i + 1024) % pages, ro);
    }
    for (unsigned i = 0; i < pages; i++) {
        unsigned target = i % 16 ? i : (i + 1024) % pages;
        errors |= *word(i) ^ (target + rounds + 1);
    }
    for (unsigned i = 0; i < pages; i += 16) {
        change(i, i, 0);
        *word(i) += 1;
    }
    __asm__ volatile("dsb ishst; tlbi vmalle1is; dsb ish; isb" ::: "memory");
    for (unsigned i = 0; i < pages; i++) {
        errors |= *word(i) ^ (i + rounds + 1 + (i % 16 == 0));
    }
    return !errors && result == (uint64_t)pages * rounds * (pages + rounds) / 2;
}
