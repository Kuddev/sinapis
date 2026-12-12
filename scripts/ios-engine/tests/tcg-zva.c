/* SPDX-License-Identifier: MIT
 * EL1 DC ZVA: check unaligned faults and neighboring blocks before timing.
 */
#include <stdint.h>

enum { page = 16384, line = 64, blocks = 4096, rounds = 2048 };
#ifdef TCG_APPLE
enum { ram = 0x70000000, uart = 0x20010000 };
#else
enum { ram = 0x40000000, uart = 0x09000000 };
#endif
enum { ro = 0x30000000, hole = 0x32000000 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint8_t arena[blocks * line] __attribute__((aligned(page)));
static int passed;
extern const char zva_vectors[];

__asm__(
    ".pushsection .text.zva_vectors,\"ax\",%progbits\n"
    ".balign 2048\n"
    "zva_vectors:\n"
    "b .Lzva_fault\n"
    ".space 0x1fc\n"
    ".Lzva_fault:\n"
    "mrs x9, esr_el1\n"
    "mrs x10, far_el1\n"
    "mrs x11, elr_el1\n"
    "cmp x11, x12\n"
    "b.ne .\n"
    "add x11, x11, #4\n"
    "msr elr_el1, x11\n"
    "eret\n"
    ".popsection\n");

static int fault_at(uintptr_t va, unsigned fsc)
{
    register uint64_t esr __asm__("x9"), far __asm__("x10");
    __asm__ volatile("mov x9, xzr; mov x10, xzr; adr x12, 1f; 1: dc zva, %2"
                     : "=&r"(esr), "=&r"(far) : "r"(va)
                     : "x11", "x12", "cc", "memory");
    /* Same-EL data abort, write, expected L2 fault and original operand. */
    return far == va && ((esr >> 26) & 63) == 0x25 &&
           (esr & 0x7f) == (0x40 | fsc);
}

static int check_block(unsigned pos)
{
    for (unsigned off = 0; off < line; off++) {
        for (unsigned i = pos - line; i < pos + 2 * line; i++) {
            arena[i] = 0xa5;
        }
        __asm__ volatile("dc zva, %0; dsb ish"
                         :: "r"(&arena[pos + off]) : "memory");
        for (unsigned i = pos - line; i < pos + 2 * line; i++) {
            if (arena[i] != (i >= pos && i < pos + line ? 0 : 0xa5)) {
                return 0;
            }
        }
    }
    return 1;
}

uint64_t prepare(void)
{
    uint64_t ctl, dczid;
    __asm__ volatile("mrs %0, sctlr_el1; mrs %1, dczid_el0"
                     : "=r"(ctl), "=r"(dczid));
    if ((dczid & 31) != 4) {
        return 0;
    }

    /* 36-bit VA, 16 KiB granule, L2 blocks. Give RAM a read-only alias. */
    root[ram >> 25] = ram | (1 << 10) | (3 << 8) | 1;
    root[ro >> 25] = root[ram >> 25] | (1 << 7);
    root[uart >> 25] = (uart & ~0x1ffffff) | (1 << 10) | (1 << 2) | 1;
    __asm__ volatile(
        "msr daifset, #15; msr vbar_el1, %0; dsb sy\n"
        "msr mair_el1, %1; msr tcr_el1, %2\n"
        "msr ttbr0_el1, %3; msr ttbr1_el1, %3; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %4; isb"
        :: "r"(zva_vectors), "r"(0x4ffull), "r"(0x751cb51cull),
           "r"(root), "r"(ctl | 1) : "memory");

    uintptr_t alias = (uintptr_t)arena - ram + ro + 47;
    arena[47] = 0xa5;
    passed = *(volatile uint8_t *)alias == 0xa5 && fault_at(alias, 14) &&
             arena[47] == 0xa5 && fault_at(hole + 29, 6) &&
             check_block(page) && check_block(2 * page - line);
    for (unsigned i = 0; i < sizeof(arena); i++) {
        arena[i] = 0xa5;
    }
    return rounds * blocks;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    if (!passed) {
        return 0;
    }
    for (unsigned r = 0; r < rounds; r++) {
        unsigned off = r % line;
        unsigned slot = (r % blocks) * line + off;
        arena[slot] = 0xa5;
        for (unsigned i = 0; i < blocks; i++) {
            __asm__ volatile("dc zva, %0"
                             :: "r"(&arena[i * line + off]) : "memory");
        }
        sum += 1 + arena[slot];
    }
    __asm__ volatile("dsb ish" ::: "memory");
    return sum;
}

int valid(uint64_t result)
{
    if (!passed || result != rounds) {
        return 0;
    }
    for (unsigned i = 0; i < sizeof(arena); i++) {
        if (arena[i]) {
            return 0;
        }
    }
    return 1;
}
