/* SPDX-License-Identifier: MIT */
/* Exercise direct A64 chains with short and long displacements in both
 * directions. Check the PC at the end of each chain, even on linked exits. */
#include <stdint.h>

enum { rounds = 65536, groups = 8 };
extern uint64_t chain(uint64_t value, unsigned repeat);

__asm__(
    ".pushsection .text.chain,\"ax\"\n"
    ".balign 4096\n"
    "chain: adr x2, 8f\n"
    "1:\n"
    ".rept 8\n"
    "  add x0, x0, #127; b 3f\n"
    "2: sub x0, x0, #128; b 4f\n"
    ".space 120\n"
    "3: add x0, x0, #128; b 2b\n"
    "4: sub x0, x0, #129; b 6f\n"
    "5: add x0, x0, #4095; b 7f\n"
    ".space 124\n"
    "6: sub x0, x0, #4095; b 5b\n"
    "7:\n"
    ".endr\n"
    "8: adr x3, 8b; cmp x2, x3; b.ne 9f\n"
    "   sub w1, w1, #1; cbnz w1, 1b\n"
    "   ret\n"
    "9: mov x0, #-1; ret\n"
    ".popsection\n");

uint64_t prepare(void)
{
    return chain(groups * 2, 1) == 0 ? rounds * groups * 6 : 0;
}

uint64_t workload(void)
{
    return chain(UINT64_C(0x200000000), rounds);
}

int valid(uint64_t sum)
{
    return sum == UINT64_C(0x200000000) - rounds * groups * 2;
}
