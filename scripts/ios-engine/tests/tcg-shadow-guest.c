/* SPDX-License-Identifier: MIT
 * Freestanding vresearch101 EL1 test. Use the same VA before and after BBM,
 * then exercise unaligned, cross-page and hot reads with normal TCG pacing.
 */
#include <stdint.h>

enum { page = 16384, pages = 512, base = 0x60000000, ram = 0x70000000,
       uart = 0x20010000, normal = (1 << 10) | (3 << 8), rounds = 1024 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2048] __attribute__((aligned(page)));
static volatile uint64_t data[pages][page / 8] __attribute__((aligned(page)));

static uint64_t ticks(void)
{
    uint64_t t;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(t) :: "memory");
    return t;
}

static void putch(char c)
{
    volatile uint32_t *port = (volatile uint32_t *)uart;
    while (port[6] & 32) {}
    *port = c;
}

static void report(const char *name, uint64_t value)
{
    char digits[20];
    unsigned n = 0;
    while (*name) {
        putch(*name++);
    }
    do {
        digits[n++] = '0' + value % 10;
        value /= 10;
    } while (value);
    while (n) {
        putch(digits[--n]);
    }
    putch('\n');
}

static uint64_t scan(void)
{
    uint64_t sum = 0;
    for (uintptr_t i = 0; i < pages * 4; i++) {
        sum += *(volatile uint64_t *)(base + 4096 * i);
    }
    return sum;
}

void test_main(void)
{
    uint64_t ctl, hz;
    __asm__ volatile("mrs %0, sctlr_el1; mrs %1, cntfrq_el0"
                     : "=r"(ctl), "=r"(hz));
    root[ram >> 25] = ram | normal | 1;
    root[uart >> 25] = (uart & ~0x1ffffff) | (1 << 10) | (1 << 2) | 1;
    root[base >> 25] = (uintptr_t)leaf | 3;
    for (unsigned i = 0; i < pages; i++) {
        leaf[i] = (uintptr_t)data[i] | normal | 3;
        for (unsigned j = 0; j < 4; j++) {
            data[i][j * 512] = 4 * i + j + 1;
        }
    }
    /* Just past the alias window: the low nine page bits match slot 0. */
    leaf[pages] = (uintptr_t)data[37] | normal | 3;
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
    const uint64_t expected = (pages * 4ull) * (pages * 4 + 1) / 2;
    uint64_t start = ticks(), initial = scan(), cold = ticks() - start;
    int valid = initial == expected;
    valid &= *(volatile uint64_t *)(uintptr_t)(base + pages * page) == 149;
    /* A global invalidation must retire every derived read translation. */
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    valid &= scan() == expected;
    start = ticks();
    for (unsigned i = 0; i < pages; i++) {
        uintptr_t va = base + i * page;
        unsigned other = (i + 1) % pages;
        leaf[i] = 0;
        __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                         :: "r"(va >> 12) : "memory");
        leaf[i] = (uintptr_t)data[other] | normal | 3;
        __asm__ volatile("dsb ishst; isb" ::: "memory");
        valid &= *(volatile uint64_t *)va == 4 * other + 1;
    }
    uint64_t remap = ticks() - start;
    uint64_t cross;
    __asm__ volatile("ldr %0, [%1]" : "=r"(cross) :
                     "r"((uintptr_t)base + page - 4) : "memory");
    valid &= cross == (9ull << 32);
    valid &= *(volatile uint64_t *)(uintptr_t)(base + pages * page) == 149;
    uint64_t sum = 0;
    start = ticks();
    for (unsigned r = 0; r < rounds; r++) {
        sum += scan();
    }
    uint64_t hot = ticks() - start;
    report("hz=", hz);
    report("cold=", cold);
    report("remap=", remap);
    report("hot=", hot);
    report("checksum=", sum);
    report("valid=", valid && sum == expected * rounds);
}
