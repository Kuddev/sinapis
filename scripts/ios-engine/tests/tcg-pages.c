/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { pages = TCG_MIB * 64, loads = 1 << 20 };
static volatile uint32_t data[pages][4096] __attribute__((aligned(16384)));
static uint32_t order[pages];

#ifdef TCG_PAGED
enum { ram = 0x70000000, alias = 0x60000000, normal = (1 << 10) | (3 << 8) };
static volatile uint64_t root[2048] __attribute__((aligned(16384)));
static volatile uint64_t leaf[(pages + 2047) & ~2047] __attribute__((aligned(16384)));

static void enable_mmu(void)
{
    uint64_t ctl;
    /* Keep code, stack, permutation and UART on identity mappings.
     * Measure random loads through a separate range of 16 KiB leaves. */
    for (unsigned i = 0; i < 4; i++) {
        root[(ram >> 25) + i] = (ram + (i << 25)) | normal | 1;
    }
    root[0x20000000 >> 25] = 0x20000000 | (1 << 10) | (1 << 2) | 1;
    for (unsigned i = 0; i < pages; i++) {
        if (!(i % 2048)) {
            root[(alias >> 25) + i / 2048] = (uintptr_t)&leaf[i] | 3;
        }
        leaf[i] = (uintptr_t)data[i] | normal | 3;
    }
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
}
#endif

uint64_t prepare(void)
{
    uint32_t state = 0xa341316c;
    for (unsigned i = 0; i < pages; i++) {
        state ^= state << 13;
        state ^= state >> 17;
        state ^= state << 5;
        unsigned pick = state % (i + 1);
        order[i] = order[pick];
        order[pick] = i;
        data[i][0] = i;
    }
#ifdef TCG_PAGED
    enable_mmu();
#endif
    return loads;
}

uint64_t workload(void)
{
#ifdef TCG_PAGED
    volatile uint32_t (*words)[4096] = (void *)(uintptr_t)alias;
#else
    volatile uint32_t (*words)[4096] = data;
#endif
    uint64_t sum = 0;
    for (unsigned i = 0; i < loads; i++) {
        sum += words[order[i & (pages - 1)]][0];
    }
    return sum;
}

int valid(uint64_t result)
{
    return result == (uint64_t)loads * (pages - 1) / 2;
}
