/* SPDX-License-Identifier: MIT
 * vresearch101, 16 KiB granules. Execute the measured loop through TTBR1:
 * even a stack spill to the identity alias would dirty the EL1 TLB.
 */
#include <stdint.h>

enum { rounds = 10000, pages = 128, page = 16384 };
enum { ram = 0x70000000, a = 0x72000000, b = 0x74000000, alias = 0x60000000 };
enum { block = 1, table = 3, af = 1 << 10, ng = 1 << 11, normal = af | (3 << 8) };
static const uint64_t high = 0xfffffff000000000ull;
static volatile uint64_t root[3][2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2][2048] __attribute__((aligned(page)));

extern uint64_t asid_loop(uint64_t, uint64_t, uint64_t, uint64_t,
                          uint64_t, uint64_t, uint64_t);

__asm__(".pushsection .text.asid,\"ax\"\n"
        "asid_loop:\n"
        /* Clear AF on a cached nG leaf. A fresh ASID must rewalk it and
         * set AF in memory (TCR.HA), even though the TTBR1 root is fixed. */
        "msr ttbr0_el1, x0; isb\n"
        "ldr x7, [x4]; cmp x7, #1; b.ne 3f\n"
        "ldr x7, [x5]; bic x7, x7, #0x400; str x7, [x5]; dsb ish\n"
        "msr ttbr0_el1, x1; isb\n"
        "ldr x7, [x4]; cmp x7, #1; b.ne 3f\n"
        "dsb ish; ldr x7, [x5]; tbz x7, #10, 3f\n"
        /* The same low VA maps different data under the two TTBR0 roots. */
        "ldr x7, [x6]; cmp x7, #2; b.ne 3f\n"
        "msr ttbr0_el1, x0; isb\n"
        "ldr x7, [x6]; cmp x7, #1; b.ne 3f\n"
        "mov x7, xzr\n"
        "1: msr ttbr0_el1, x1; isb\n"
        "mov x8, x0; mov x0, x1; mov x1, x8\n"
        "mov x9, #128; mov x10, x3\n"
        "2: ldr x11, [x10]; add x10, x10, #4, lsl #12\n"
        "add x7, x7, x11; subs x9, x9, #1; b.ne 2b\n"
        "subs x2, x2, #1; b.ne 1b\n"
        "mov x0, x7; ret\n"
        "3: mov x0, xzr; ret\n"
        ".popsection");

uint64_t prepare(void)
{
    uint64_t ctl;
    /* 36-bit VA per range, L2 roots, TG0=10, TG1=01, hardware AF. */
    uint64_t tcr = (1ull << 39) | 0x751cb51c;
    for (unsigned i = 0; i < 3; i++) {
        root[i][ram >> 25] = ram | normal | block;
    }
    for (unsigned i = 0; i < 2; i++) {
        root[i][0x20000000 >> 25] = 0x20000000 | af | (1 << 2) | block;
        root[i][alias >> 25] = (i ? b : a) | normal | ng | block;
    }
    root[2][alias >> 25] = (uintptr_t)leaf[0] | table;
    root[2][a >> 25] = (uintptr_t)leaf[1] | table;
    leaf[0][0] = a | normal | ng | 3;
    *(volatile uint64_t *)(uintptr_t)a = 1;
    *(volatile uint64_t *)(uintptr_t)b = 2;
    for (unsigned i = 0; i < pages; i++) {
        uintptr_t pa = a + (256 + i) * page;
        *(volatile uint64_t *)pa = i + 1;
        leaf[1][256 + i] = pa | normal | 3;
    }
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %3; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %4; isb"
        :: "r"(0x4ffull), "r"(tcr), "r"(root[0]), "r"(root[2]),
           "r"(ctl | 1) : "memory");
    return rounds;
}

uint64_t workload(void)
{
    __typeof__(&asid_loop) run = (__typeof__(&asid_loop))(
        high | (uintptr_t)asid_loop);
    return run((1ull << 56) | (uintptr_t)root[0],
               (2ull << 56) | (uintptr_t)root[1], rounds,
               high | (a + 256 * page), high | alias,
               high | (uintptr_t)leaf[0], alias);
}

int valid(uint64_t result)
{
    return result == rounds * pages * (pages + 1) / 2;
}
