/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { pages = TCG_MIB * 64, loads = 1 << 20 };
static volatile uint32_t data[pages][4096] __attribute__((aligned(16384)));
static uint32_t order[pages];

uint64_t prepare(void)
{
    uint32_t state = 0xa341316c;
    for (unsigned i = 0; i < pages; i++) {
        state ^= state << 13;
        state ^= state >> 17;
        state ^= state << 5;
        unsigned pick = state % (i + 1);
        order[i] = order[pick];
        order[pick] = i;
        data[i][0] = i;
    }
    return loads;
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (unsigned i = 0; i < loads; i++) {
        sum += data[order[i & (pages - 1)]][0];
    }
    return sum;
}

int valid(uint64_t result)
{
    return result == (uint64_t)loads * (pages - 1) / 2;
}
