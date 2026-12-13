/* SPDX-License-Identifier: MIT
 * AArch64 virt or vresearch101, EL1, normal TCG pacing (no icount).
 */
#include <stdint.h>

extern uint64_t prepare(void);
extern uint64_t workload(void);
extern int valid(uint64_t result);

static void putch(char c)
{
#ifdef TCG_APPLE
    volatile uint32_t *uart = (volatile uint32_t *)0x20010000;
#else
    volatile uint32_t *uart = (volatile uint32_t *)0x09000000;
#endif
    while (uart[6] & 32) {}
    *uart = c;
}

static void report(const char *key, uint64_t value)
{
    char buf[20];
    unsigned n = 0;
    while (*key) {
        putch(*key++);
    }
    do {
        buf[n++] = '0' + value % 10;
        value /= 10;
    } while (value);
    while (n) {
        putch(buf[--n]);
    }
    putch('\n');
}

static uint64_t ticks(void)
{
    uint64_t count;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(count) :: "memory");
    return count;
}

static uint64_t cycles(void)
{
#ifdef TCG_NO_PMU
    return 0;
#else
    uint64_t count;
    __asm__ volatile("isb; mrs %0, pmccntr_el0" : "=r"(count) :: "memory");
    return count;
#endif
}

void test_main(void)
{
    uint64_t hz;
#ifdef TCG_NO_PMU
    __asm__ volatile("mrs %0, cntfrq_el0" : "=r"(hz));
#else
    __asm__ volatile("mrs %0, cntfrq_el0; msr pmcr_el0, %1; "
                     "msr pmcntenset_el0, %2; isb"
                     : "=&r"(hz) : "r"(0x45ull), "r"(1ull << 31) : "memory");
#endif
    uint64_t ops = prepare();
    uint64_t start = ticks(), first = cycles();
    uint64_t result = workload();
    uint64_t elapsed = cycles() - first;
    uint64_t duration = ticks() - start;
    report("hz=", hz);
    report("ops=", ops);
    report("checksum=", result);
    report("cycles=", elapsed);
    report("ticks=", duration);
    int failed = !valid(result) || !duration;
#ifndef TCG_NO_PMU
    failed |= !elapsed;
#endif
#ifdef TCG_QUERY_JIT
    /* Keep the translation cache alive for the host's x-query-jit. */
    report("valid=", !failed);
    for (;;) {
        __asm__ volatile("wfi");
    }
#else
    uint64_t exit_info[] = {0x20026, failed};
    register uint64_t reason __asm__("x0") = 0x20;
    register uint64_t args __asm__("x1") = (uintptr_t)exit_info;
    __asm__ volatile("hlt #0xf000" : "+r"(reason) : "r"(args) : "memory");
    for (;;) {}
#endif
}
