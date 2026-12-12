/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { count = 500000 };
static uint64_t initial;

uint64_t prepare(void)
{
    __asm__ volatile("mrs %0, S3_6_C15_C12_4" : "=r"(initial));
    return count;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (uint64_t n = 1; n <= count; n++) {
        uint64_t out;
        __asm__ volatile("msr S3_6_C15_C12_4, %1; mrs %0, S3_6_C15_C12_4"
                         : "=r"(out) : "r"(n));
        sum += out;
    }
    return sum;
}

int valid(uint64_t result)
{
    return initial == 1 && result == (uint64_t)count * (count + 1) / 2;
}
