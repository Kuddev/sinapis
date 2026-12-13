/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { calls = 200000 };
static uint64_t failures;

static __attribute__((noinline)) uint64_t sign_call(uint64_t modifier)
{
    uint64_t a, b, sa, sb;
    uintptr_t lr = (uintptr_t)__builtin_return_address(0);
    __asm__ volatile(
        "mov %0, %5; mov %1, %5\n"
        "pacia %0, %4; pacib %1, %4\n"
        "mov %2, %0; mov %3, %1\n"
        "autia %0, %4; autib %1, %4\n"
        "eor %0, %0, %5; eor %1, %1, %5"
        : "=&r"(a), "=&r"(b), "=&r"(sa), "=&r"(sb) : "r"(modifier), "r"(lr));
    failures |= a | b;
    return sa ^ sb;
}

uint64_t prepare(void)
{
    uint64_t ctl;
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "msr tcr_el1, %0; msr apiakeylo_el1, %1; msr apiakeyhi_el1, %2\n"
        "msr apibkeylo_el1, %2; msr apibkeyhi_el1, %1\n"
        "msr sctlr_el1, %3; isb" ::
        "r"(16ull | (16ull << 16)), "r"(0x123456789abcdef0ull),
        "r"(0xfedcba9876543210ull), "r"(ctl | (3ull << 30)) : "memory");
    sign_call(0);
    return calls;
}

uint64_t workload(void)
{
    uint64_t hash = 0;
    for (unsigned i = 1; i <= calls; i++) {
        hash = ((hash << 7) | (hash >> 57)) ^ sign_call(i);
    }
    return hash;
}

int valid(uint64_t result)
{
    uint64_t isar;
    __asm__ volatile("mrs %0, id_aa64isar1_el1" : "=r"(isar));
    int noop = ((isar >> 8) & 15) == 15;
    return !failures && (noop == (result == 0));
}
