/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { calls = 200000 };
extern const char eret_vectors[];

/* EL1 synchronous exceptions with either SP_EL0 or SP_EL1. */
__asm__(
    ".pushsection .text.eret_vectors,\"ax\",%progbits\n"
    ".balign 2048\n"
    "eret_vectors:\n"
    "b .Lsvc\n"
    ".space 0x1fc\n"
    ".Lsvc:\n"
    "mrs x10, esr_el1\n"
    "ubfx x10, x10, #26, #6\n"
    "cmp x10, #0x15\n"
    "cinc x9, x9, eq\n"
    "eret\n"
    ".popsection\n");

uint64_t prepare(void)
{
    __asm__ volatile("msr daifset, #15; msr vbar_el1, %0; isb"
                     :: "r"(eret_vectors) : "memory");
    return calls;
}

uint64_t workload(void)
{
    uint64_t count, remaining = calls;
    __asm__ volatile(
        "mov x9, xzr\n"
        "1: svc #0\n"
        "subs %1, %1, #1\n"
        "b.ne 1b\n"
        "mov %0, x9"
        : "=r"(count), "+r"(remaining) :: "x9", "x10", "cc", "memory");
    return count;
}

int valid(uint64_t result)
{
    return result == calls;
}
