/* SPDX-License-Identifier: MIT
 * Two APs race on both widths and toggle one shared bit. Half the toggles
 * must observe a set bit, independent of which CPU won each update.
 * The positive increments of a shared maximum must sum to its final value.
 */
#include <stdint.h>

enum { rounds = 250000 };
#ifdef TCG_PAIR_RACE
/* A separate data page avoids code protection on the shared counter.
 * Keep start and done at the same offsets in both PSCI workloads. */
static struct {
    uint64_t count, complement, pad;
    uint64_t start, done;
} shared __attribute__((aligned(16384))) = { .complement = UINT64_MAX };
#else
static struct {
    uint64_t count;
    uint32_t narrow, lock;
    uint64_t protected_count;
    uint64_t start, done, toggle, maximum;
} shared __attribute__((aligned(64)));
#endif

extern uint64_t race(void *arg);
extern void other_ap(void);
static int started;

/* Leaf routine shared by the boot CPU and the stackless PSCI secondary. */
__asm__(".text\n"
        "other_ap: add x12, x0, #24\n"
        "1: ldar x1, [x12]; cbz x1, 1b\n"
        "mov x13, x0; bl race\n"
        "add x13, x13, #32; stlr x0, [x13]\n"
        "2: wfi; b 2b\n"
#ifdef TCG_PAIR_RACE
        /* Check both halves after every CASPAL, including failed attempts.
         * Each sum starts at one because zero denotes an unfinished AP. */
        "race: mov x2, #1; mov x8, #0; mov x9, #-1\n"
        "ldr x6, [x0, #24]\n"
        "3: mov x7, x8; add x10, x8, #1; mvn x11, x10\n"
        "caspal x8, x9, x10, x11, [x0]\n"
        "mvn x12, x9; cmp x12, x8; b.ne 4f\n"
        "cmp x8, x7; b.ne 3b\n"
        "add x2, x2, x8; mov x8, x10; mov x9, x11\n"
        "subs x6, x6, #1; b.ne 3b; mov x0, x2; ret\n"
        "4: mov x0, #-1; ret\n");
#else
        "race: mov x1, #1; mov x2, #0\n"
        "add x3, x0, #8; add x4, x0, #12; add x5, x0, #16\n"
        "add x14, x0, #40; add x16, x0, #48\n"
        "ldr x6, [x0, #24]\n"
        "3: ldaddal x1, x7, [x0]; ldadd w1, w8, [x3]\n"
        "add x2, x2, x7; add x2, x2, x8\n"
        "add x7, x7, #1; ldumaxal x7, x17, [x16]\n"
        "subs x7, x7, x17; csel x7, x7, xzr, hi; add x2, x2, x7\n"
        "ldeoral x1, x15, [x14]; add x2, x2, x15\n"
        "4: mov w9, wzr; casa w9, w1, [x4]; cbnz w9, 4b\n"
        "ldr x10, [x5]; add x10, x10, #1; str x10, [x5]\n"
        "swpl wzr, w11, [x4]; cmp w11, #1; b.ne .\n"
        "subs x6, x6, #1; b.ne 3b\n"
        "mov x0, x2; ret\n");
#endif

uint64_t prepare(void)
{
    register uint64_t op __asm__("x0") = 0xc4000003;
    register uint64_t id __asm__("x1") = 1;
    register uint64_t entry __asm__("x2") = (uintptr_t)other_ap;
    register uint64_t arg __asm__("x3") = (uintptr_t)&shared;
    __asm__ volatile("hvc #0" : "+r"(op), "+r"(id), "+r"(entry), "+r"(arg)
                     :: "memory", "cc");
    started = !op;
    return 2 * rounds;
}

uint64_t workload(void)
{
    if (!started) {
        return 0;
    }
    __atomic_store_n(&shared.start, rounds, __ATOMIC_RELEASE);
    uint64_t sum = race(&shared), other;
    do {
        other = __atomic_load_n(&shared.done, __ATOMIC_ACQUIRE);
    } while (!other);
    return sum + other;
}

int valid(uint64_t result)
{
    uint64_t n = 2 * rounds;
#ifdef TCG_PAIR_RACE
    return shared.count == n && shared.complement == ~n &&
           result == n * (n - 1) / 2 + 2;
#else
    return shared.count == n && shared.narrow == n && !shared.lock &&
           shared.protected_count == n && !shared.toggle &&
           shared.maximum == n && result == n * n + n / 2;
#endif
}
