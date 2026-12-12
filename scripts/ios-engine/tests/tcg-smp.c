/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { work = 96000000 };
static struct {
    uint64_t iterations, done;
} __attribute__((aligned(64))) workers[8];
static unsigned cores;
extern void secondary(void);

/* PSCI supplies the slot pointer in x0. No stack is needed on secondaries. */
__asm__(".text\n"
        "secondary: ldar x1, [x0]; cbz x1, secondary\n"
        "mov x2, #0\n"
        "1: add x2, x2, #1; subs x1, x1, #1; b.ne 1b\n"
        "add x0, x0, #8; stlr x2, [x0]\n"
        "2: wfi; b 2b\n");

uint64_t prepare(void)
{
    for (cores = 1; cores < 8; cores++) {
        register uint64_t op __asm__("x0") = 0xc4000003; /* CPU_ON */
        register uint64_t id __asm__("x1") = cores;
        register uint64_t entry __asm__("x2") = (uintptr_t)secondary;
        register uint64_t arg __asm__("x3") = (uintptr_t)&workers[cores];
        __asm__ volatile("hvc #0" : "+r"(op), "+r"(id), "+r"(entry), "+r"(arg)
                         :: "memory", "cc");
        if (op) {
            break;
        }
    }
    return work;
}

uint64_t workload(void)
{
    uint64_t chunk = work / cores, n = chunk + work % cores, total = 0;
    for (unsigned i = 1; i < cores; i++) {
        __atomic_store_n(&workers[i].iterations, chunk, __ATOMIC_RELEASE);
    }
    __asm__ volatile("1: add %0, %0, #1; subs %1, %1, #1; b.ne 1b"
                     : "+&r"(total), "+r"(n) :: "cc");
    for (unsigned i = 1; i < cores; i++) {
        uint64_t value;
        do {
            value = __atomic_load_n(&workers[i].done, __ATOMIC_ACQUIRE);
        } while (!value);
        total += value;
    }
    return ((uint64_t)cores << 48) | total;
}

int valid(uint64_t result)
{
    return (result & 0xffffffffffffull) == work;
}
