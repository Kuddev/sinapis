/* SPDX-License-Identifier: MIT
 * Exercise direct calls across the return stack's wrap boundary. Stale or
 * unmatched entries must fall back to the architectural return target.
 */
#include <stdint.h>

enum { iterations = 32768, depth = 23 };
extern uint64_t descend(unsigned levels, unsigned invalidate);
extern uint64_t unmatched(void);
static int warmed;

__asm__(
    ".text\n"
    "descend: cbz w0, 1f\n"
    "stp x0, x30, [sp, #-16]!\n"
    "sub w0, w0, #1\n"
    "bl descend\n"
    "ldp x2, x30, [sp], #16\n"
    "add x0, x0, x2\n"
    "ret\n"
    "1: cbz w1, 2f\n"
    "tlbi vmalle1; dsb ish; isb\n"
    "2: ret\n"
    /* Consume a prediction without pushing one. The following RET must
     * still reach the caller even when the cursor wrapped backwards. */
    "unmatched: adr x16, 3f; ret x16\n"
    "3: mov x0, #91; ret\n");

static uint64_t expected(unsigned n)
{
    return (uint64_t)n * (n + 1) / 2;
}

uint64_t prepare(void)
{
    warmed = 1;
    for (unsigned i = 0; i < 264; i++) {
        warmed &= descend(i, i % 7 == 0) == expected(i);
        warmed &= unmatched() == 91;
    }
    return iterations * (depth + 1);
}

uint64_t workload(void)
{
    uint64_t sum = 0;
    for (unsigned i = 0; i < iterations; i++) {
        sum += descend(depth, 0);
    }
    return sum;
}

int valid(uint64_t sum)
{
    return warmed && sum == iterations * expected(depth);
}
