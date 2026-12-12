/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { count = 250000 };
static uint64_t perms, mask, user;

uint64_t prepare(void)
{
    __asm__ volatile("mrs %0, S3_6_C15_C1_6; mrs %1, S3_6_C15_C3_0;"
                     "mrs %2, S3_6_C15_C1_5"
                     : "=r"(perms), "=r"(mask), "=r"(user));
    return count;
}

uint64_t workload(void)
{
    uint64_t bad = 0;
    for (uint64_t n = 1; n <= count; n++) {
        /* Mostly unchanged writes, with real EL1 changes every 64 trips. */
        uint64_t value = perms ^ ((n >> 6) & 1), got, echo;
        __asm__ volatile(
            "msr S3_6_C15_C1_5, %2; msr S3_6_C15_C1_6, %3;"
            "msr S3_6_C15_C3_0, %4; mrs %0, S3_6_C15_C1_6;"
            "mrs %1, S3_6_C15_C3_0"
            : "=r"(got), "=r"(echo) : "r"(user), "r"(value), "r"(n) : "memory");
        bad |= (got ^ value) | (echo ^ n);
    }
    __asm__ volatile("msr S3_6_C15_C1_6, %0; msr S3_6_C15_C3_0, %1; isb"
                     :: "r"(perms), "r"(mask) : "memory");
    return bad ? ~0ull : perms;
}

int valid(uint64_t result)
{
    uint64_t restored;
    __asm__ volatile("mrs %0, S3_6_C15_C1_6" : "=r"(restored));
    return result != ~0ull && result == perms && restored == perms;
}
