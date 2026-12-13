/* SPDX-License-Identifier: MIT
 * Authored A64 virt-board workload. CNTVCT measures guest virtual time with
 * normal TCG pacing (no icount). No firmware or guest disk is required.
 */
#include <stdint.h>

static volatile uint32_t pages[16 * 1024 * 1024 / sizeof(uint32_t)] __attribute__((aligned(16384)));

static uint64_t counter(void)
{
    uint64_t value;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(value) :: "memory");
    return value;
}

static void putc_uart(char value)
{
    volatile uint32_t *uart = (volatile uint32_t *)0x09000000;
    while (uart[6] & 32) {}
    *uart = value;
}

static void report(const char *name, uint64_t value)
{
    char digits[20];
    unsigned count = 0;
    while (*name) {
        putc_uart(*name++);
    }
    do {
        digits[count++] = '0' + value % 10;
        value /= 10;
    } while (value);
    while (count) {
        putc_uart(digits[--count]);
    }
    putc_uart('\n');
}

void test_main(void)
{
    uint64_t cpacr, hz;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(cpacr));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(cpacr | (3u << 20)));
    __asm__ volatile("mrs %0, cntfrq_el0" : "=r"(hz));
    report("counter_hz=", hz);
    uint32_t iterations = 8000000, checksum;
    uint64_t start = counter();
    __asm__ volatile(
        "movi v0.4s, #0\n"
        "movi v1.4s, #1\n"
        "1: add v0.4s, v0.4s, v1.4s\n"
        "add v0.4s, v0.4s, v1.4s\n"
        "subs %w0, %w0, #1\n"
        "b.ne 1b\n"
        "umov %w1, v0.s[2]"
        : "+r"(iterations), "=r"(checksum) :: "v0", "v1", "cc", "memory");
    report("simd_ticks=", counter() - start);
    for (unsigned page = 0; page < 1024; page++) {
        pages[page * 4096] = page;
    }
    uint32_t sum = 0;
    start = counter();
    for (unsigned pass = 0; pass < 2048; pass++) {
        for (unsigned page = 0; page < 1024; page++) {
            sum += pages[((page * 97) % 1024) * 4096];
        }
    }
    report("page_ticks=", counter() - start);
    report("simd_sum=", checksum);
    report("page_sum=", sum);
    uint64_t exit_info[] = {0x20026, checksum != 16000000 || sum != 1023u * 512 * 2048};
    register uint64_t reason __asm__("x0") = 0x20;
    register uint64_t args __asm__("x1") = (uintptr_t)exit_info;
    __asm__ volatile("hlt #0xf000" : "+r"(reason) : "r"(args) : "memory");
    for (;;) {}
}
