/* SPDX-License-Identifier: MIT
 * EL0 on vresearch101. Two writable mappings share the low 32 address
 * bits. Their tags must stay distinct even with a narrow TLB index.
 */
#include <stdint.h>

enum { ram = 0x70000000, uart = 0x20000000, a = 0x72000000, b = 0x74000000,
       low = 0x60000000, code = 0x50000000, page = 16384, blocks = 4096,
       normal = (1 << 10) | (3 << 8) | 1, user = normal | (1 << 6) };
static const uintptr_t high = UINT64_C(0x160000000);
static volatile uint64_t root[2048] __attribute__((aligned(page)));
extern const char vectors[], user_start[];
extern uint64_t enter_user(uintptr_t pc, uintptr_t lo, uintptr_t hi);

__asm__(
    ".pushsection .text.user,\"ax\"\n"
    ".balign 2048\n"
    "vectors: .space 0x400\n"
    /* A fault instead of the final SVC fails the checksum. */
    "mrs x9, esr_el1; lsr x9, x9, #26; cmp x9, #0x15\n"
    "csel x0, x0, xzr, eq\n"
    "mov x9, #0x3c5; msr spsr_el1, x9; msr elr_el1, x30; eret\n"
    "enter_user:\n"
    "mov x9, #0x3c0; msr spsr_el1, x9; msr elr_el1, x0; eret\n"
    "user_start:\n"
    "mov x3, #3; mov x4, #7\n"
    "str x3, [x1]; str x4, [x2]\n"
    "ldaddal x3, x5, [x1]; ldaddal x4, x6, [x2]\n"
    "add x0, x5, x6\n"
    /* Each block is translated once, as on a cold application path. */
    ".rept 4096\n"
    "ldr x5, [x2]; add x5, x5, #1; str x5, [x2]\n"
    "add x0, x0, x5; b 1f\n"
    "1:\n"
    ".endr\n"
    "ldr x5, [x1]; add x0, x0, x5; svc #0\n"
    ".popsection\n");

uint64_t prepare(void)
{
    uint64_t ctl;
    root[ram >> 25] = ram | normal;
    root[uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    root[code >> 25] = ram | user | (1 << 7);
    root[low >> 25] = a | user;
    root[high >> 25] = b | user;
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "msr daifset, #15; msr vbar_el1, %0; dsb sy\n"
        "msr mair_el1, %1; msr tcr_el1, %2; msr ttbr0_el1, %3; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %4; isb"
        :: "r"(vectors), "r"(0x4ffull), "r"(0x751cb51cull), "r"(root),
           "r"(ctl | 1) : "memory");
    return blocks;
}

uint64_t workload(void)
{
    return enter_user((uintptr_t)user_start - ram + code, low, high);
}

int valid(uint64_t result)
{
    return result == 10 + 6 + blocks * 14 + blocks * (blocks + 1) / 2;
}
