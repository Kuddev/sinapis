/* SPDX-License-Identifier: MIT
 * Repeated direct-slot collisions between two 16 KiB EL1 mappings.
 * Each page has its own backing and carries an independent sequence.
 */
#include <stdint.h>

enum { page = 16384, ram = 0x70000000, phys = 0x72000000, uart = 0x20000000,
       first = 0x60200000, second = first + (TCG_GAP_MIB << 20),
       normal = (1 << 10) | (3 << 8), rounds = 65536 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaves[5][2048] __attribute__((aligned(page)));
static uint64_t errors;

static volatile uint64_t *word(uintptr_t addr)
{
    return (volatile uint64_t *)addr;
}

static volatile uint64_t *leaf(unsigned va)
{
    unsigned table = (va >> 25) - (first >> 25);
    return &leaves[table][(va >> 14) & 2047];
}

static void change(unsigned va, unsigned pa)
{
    *leaf(va) = 0;
    __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                     :: "r"((uint64_t)va >> 12) : "memory");
    *leaf(va) = pa | normal | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
}

uint64_t prepare(void)
{
    uint64_t ctl;
    root[ram >> 25] = ram | normal | 1;
    root[phys >> 25] = phys | normal | 1;
    root[uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    for (unsigned i = 0; i < 5; i++) {
        root[(first >> 25) + i] = (uintptr_t)leaves[i] | 3;
    }
    *leaf(first) = phys | normal | 3;
    *leaf(second) = (phys + page) | normal | 3;
#ifdef TCG_VICTIM_GUARDS
    /* A split access must not continue into either adjacent host page. */
    *leaf(first + page) = (phys + 4 * page) | normal | 3;
    *leaf(second + page) = (phys + 6 * page) | normal | 3;
#endif
    *word(phys) = 7;
    *word(phys + page) = 13;
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
    return 4 * rounds;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (uint64_t i = 0; i < rounds; i++) {
#ifdef TCG_CONFLICT_BURSTS
        if (!(i & 255)) {
            __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
        }
#endif
        uint64_t a = *word(first), b = *word(second);
        errors |= (a ^ (7 + i)) | (b ^ (13 + 3 * i));
        *word(first) = a + 1;
        *word(second) = b + 3;
        sum += a + b;
    }
    return sum;
}

#ifdef TCG_VICTIM_GUARDS
static void check_edges(void)
{
    for (unsigned i = 0; i < 128; i++) {
        unsigned va = (i & 1) ? first : second;
        unsigned pa = (i & 1) ? phys : phys + page;
        unsigned next = phys + ((i & 1) ? 4 : 6) * page;
        uint64_t edge = va + page - 4;
        uint64_t value = UINT64_C(0xa1020304b5060708) + i;
        uint64_t loaded;
        __asm__ volatile("str %1, [%2]; ldr %0, [%2]"
                         : "=r"(loaded) : "r"(value), "r"(edge) : "memory");
        errors |= loaded ^ value;
        errors |= *word(pa + page - 8) ^ (value << 32);
        errors |= *word(next) ^ (value >> 32);
        uint64_t old = __atomic_fetch_add(word(va + 64), 1, __ATOMIC_SEQ_CST);
        errors |= old ^ (i / 2);
        errors |= *word(pa + 64) ^ (old + 1);
    }
}
#endif

int valid(uint64_t result)
{
    errors |= *word(phys) ^ (7 + rounds);
    errors |= *word(phys + page) ^ (13 + 3 * rounds);
#ifdef TCG_VICTIM_GUARDS
    check_edges();
#endif
    /* A sparse rehash must retain both dirty tracking and code aliases. */
    unsigned (*run)(void) = (void *)(uintptr_t)(phys + 256);
    for (unsigned i = 1; i <= 3; i++) {
        *word(first + 256) = UINT64_C(0xd65f03c052800000) | (i << 5);
        __asm__ volatile("dsb ish; isb" ::: "memory");
        errors |= run() ^ i;
    }
    change(first, phys + page);
    change(second, phys);
    errors |= *word(first) ^ (13 + 3 * rounds);
    errors |= *word(second) ^ (7 + rounds);
    *word(first) = 99;
    *word(second) = 101;
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    errors |= (*word(phys) ^ 101) | (*word(phys + page) ^ 99);
    return !errors && result == (uint64_t)rounds * (20 + 2 * (rounds - 1));
}
