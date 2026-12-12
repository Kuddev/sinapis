/* SPDX-License-Identifier: MIT
 * AArch64 virt, EL1, normal TCG pacing (no icount).
 */
#include <stdint.h>

extern uint64_t prepare(void);
extern uint64_t workload(void);
extern int valid(uint64_t result);

static void putch(char c)
{
    volatile uint32_t *uart = (volatile uint32_t *)0x09000000;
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
    uint64_t count;
    __asm__ volatile("isb; mrs %0, pmccntr_el0" : "=r"(count) :: "memory");
    return count;
}

void test_main(void)
{
    uint64_t hz;
    __asm__ volatile("mrs %0, cntfrq_el0; msr pmcr_el0, %1; "
                     "msr pmcntenset_el0, %2; isb"
                     : "=&r"(hz) : "r"(0x45ull), "r"(1ull << 31) : "memory");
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
    uint64_t exit_info[] = {0x20026, !valid(result) || !elapsed || !duration};
    register uint64_t reason __asm__("x0") = 0x20;
    register uint64_t args __asm__("x1") = (uintptr_t)exit_info;
    __asm__ volatile("hlt #0xf000" : "+r"(reason) : "r"(args) : "memory");
    for (;;) {}
}
