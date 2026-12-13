/* SPDX-License-Identifier: MIT */
/* AArch64 trailing-zero idiom on CPUs without FEAT_CSSC. */
#include <stdint.h>

enum { rounds = 1 << 19 };
static uint64_t errors;

static uint64_t next(uint64_t x)
{
    return x * UINT64_C(6364136223846793005) + 1;
}

static void check(uint64_t x)
{
    uint64_t reverse = 0, n64, n32, other, flags;
    unsigned low = 64, high = 32;

    for (unsigned i = 0; i < 64; i++) {
        unsigned bit = (x >> i) & 1;
        reverse = (reverse << 1) | bit;
        if (bit && low == 64) {
            low = i;
        }
        if (bit && i >= 32 && high == 32) {
            high = i - 32;
        }
    }
    unsigned word = low < 32 ? low : 32;

    /* Overwrite the input in both widths and check NZCV preservation. */
    n64 = n32 = x;
    __asm__ volatile("msr nzcv, %3; rbit %0, %0; clz %0, %0; "
                     "rbit %w1, %w1; clz %w1, %w1; mrs %2, nzcv"
                     : "+&r"(n64), "+&r"(n32), "=r"(flags)
                     : "r"(UINT64_C(0xb0000000)) : "cc");
    errors |= (n64 ^ low) | (n32 ^ word) | (flags ^ UINT64_C(0xb0000000));

    /* The reversed value remains visible when CLZ writes elsewhere. */
    __asm__ volatile("rbit %0, %2; clz %1, %0"
                     : "=&r"(other), "=r"(n64) : "r"(x));
    errors |= (other ^ reverse) | (n64 ^ low);

    /* A mixed-width pair operates on the truncated or zero-extended result. */
    __asm__ volatile("rbit %0, %2; clz %w0, %w0; "
                     "rbit %w1, %w2; clz %1, %1"
                     : "=&r"(n32), "=r"(n64) : "r"(x));
    errors |= (n32 ^ high) | (n64 ^ (32 + word));

    /* Intervening writes, zero registers and a branch ending the TB. */
    __asm__ volatile("rbit %0, %3; mov %0, #1; clz %0, %0; "
                     "rbit xzr, %3; clz %1, xzr; "
                     "rbit %2, %3; b 1f; 1: clz %2, %2"
                     : "=&r"(other), "=&r"(n32), "=r"(n64) : "r"(x));
    errors |= (other ^ 63) | (n32 ^ 64) | (n64 ^ low);

    __asm__ volatile("rbit %0, xzr; clz %0, %0; "
                     "rbit %w1, wzr; clz %w1, %w1"
                     : "=&r"(n64), "=r"(n32));
    errors |= (n64 ^ 64) | (n32 ^ 32);
}

uint64_t prepare(void)
{
    uint64_t x = UINT64_C(0x704c29ee690dd629);
    check(0);
    check(UINT64_MAX);
    for (unsigned i = 0; i < 64; i++) {
        check(UINT64_C(1) << i);
    }
    for (unsigned i = 0; i < 1024; i++) {
        x = next(x);
        check(x);
    }
    return 2 * rounds;
}

uint64_t workload(void)
{
    uint64_t x = UINT64_C(0xfedcba9876543210), sum = 0;
    for (unsigned i = 0; i < rounds; i++) {
        uint64_t a, b;
        x = next(x);
        __asm__ volatile("rbit %0, %2; clz %0, %0; "
                         "lsr %1, %2, #32; rbit %w1, %w1; clz %w1, %w1"
                         : "=&r"(a), "=r"(b) : "r"(x));
        sum += a + b;
    }
    return sum;
}

int valid(uint64_t result)
{
    return !errors && result == 1047962;
}
