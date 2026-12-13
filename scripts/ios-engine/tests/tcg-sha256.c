/* SPDX-License-Identifier: MIT */
/* Exercise ARM SHA-256 rounds, schedule updates and overlapping registers. */
#include <stdint.h>

enum { rounds = 1 << 16 };
static _Alignas(16) const uint32_t seed[16] = {
    1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16
};
static _Alignas(16) uint32_t output[16];

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    return 8 * rounds;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension crypto\n"
                     "ldp q0, q1, [%1]; ldp q2, q3, [%1, #32]\n"
                     "1: mov v4.16b, v0.16b\n"
                     "sha256h q0, q1, v2.4s\n"
                     "sha256h2 q1, q4, v2.4s\n"
                     "sha256su0 v2.4s, v3.4s\n"
                     "sha256su1 v3.4s, v0.4s, v1.4s\n"
                     "sha256h q0, q0, v0.4s\n"
                     "sha256h2 q1, q0, v1.4s\n"
                     "sha256su0 v2.4s, v2.4s\n"
                     "sha256su1 v3.4s, v3.4s, v3.4s\n"
                     "subs %w0, %w0, #1; b.ne 1b\n"
                     "stp q0, q1, [%2]; stp q2, q3, [%2, #32]"
                     : "+&r"(n) : "r"(seed), "r"(output)
                     : "v0", "v1", "v2", "v3", "v4", "cc", "memory");
    uint64_t sum = 0;
    for (unsigned i = 0; i < 16; i++) {
        sum = sum * 257 + output[i];
    }
    return sum;
}

int valid(uint64_t result)
{
    return result == UINT64_C(17229702917411913986);
}
