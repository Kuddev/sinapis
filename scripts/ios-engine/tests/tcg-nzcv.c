/* SPDX-License-Identifier: MIT
 * Exercise flag-setting A64 arithmetic with full-width register inputs.
 * Validate results before timing flag consumers in a separate hot loop.
 */
#include <stdint.h>

enum { rounds = 1 << 19 };
static uint64_t errors;

static uint64_t flags(uint64_t a, uint64_t b, int wide, int sub, uint64_t *out)
{
    uint64_t sign = UINT64_C(1) << (wide ? 63 : 31);
    uint64_t mask = sign | (sign - 1);
    a &= mask;
    b &= mask;
    uint64_t r = (sub ? a - b : a + b) & mask;
    uint64_t overflow = (a ^ r) & (sub ? a ^ b : ~(a ^ b)) & sign;
    *out = r;
    return ((!!(r & sign) * 8u) | (!r * 4u) |
            ((sub ? a >= b : r < a) * 2u) | !!overflow) * UINT64_C(0x10000000);
}

#define CHECK(insn, wide, sub, operand) do {                            \
    uint64_t r, f, want;                                               \
    __asm__ volatile(insn "; mrs %1, nzcv"                             \
                     : "=&r"(r), "=r"(f) : "r"(a), "r"(b) : "cc");    \
    errors |= f ^ flags(a, operand, wide, sub, &want);                  \
    errors |= r ^ want;                                                \
} while (0)

static void check(uint64_t a, uint64_t b)
{
    CHECK("subs %0, %2, %2", 1, 1, a);
    CHECK("adds %0, %2, %3", 1, 0, b);
    CHECK("subs %0, %2, %3", 1, 1, b);
    CHECK("adds %w0, %w2, %w3", 0, 0, b);
    CHECK("subs %w0, %w2, %w3", 0, 1, b);
    CHECK("adds %0, %2, #1", 1, 0, 1);
    CHECK("subs %w0, %w2, #1", 0, 1, 1);
    CHECK("subs %0, %2, #128", 1, 1, 128);
    CHECK("adds %w0, %w2, #128", 0, 0, 128);
    CHECK("subs %w0, %w2, #0", 0, 1, 0);
    CHECK("subs %w0, %w2, %w3, lsr #5", 0, 1, (uint32_t)b >> 5);
    CHECK("adds %0, %2, %w3, sxtw #2", 1, 0, (uint64_t)(int32_t)b << 2);
    CHECK("subs %w0, %w2, %w3, lsl #3", 0, 1, b << 3);
    uint64_t f, ignored;
    __asm__ volatile("cmp %1, %2; ccmp %w1, %w2, #9, hs; mrs %0, nzcv"
                     : "=r"(f) : "r"(a), "r"(b) : "cc");
    errors |= f ^ (a >= b ? flags(a, b, 0, 1, &ignored) : UINT64_C(0x90000000));
    __asm__ volatile("cmn %w1, %w2; ccmn %1, %2, #6, vs; mrs %0, nzcv"
                     : "=r"(f) : "r"(a), "r"(b) : "cc");
    errors |= f ^ ((flags(a, b, 0, 0, &ignored) & (1u << 28)) ?
                   flags(a, b, 1, 0, &ignored) : UINT64_C(0x60000000));
    /* A constant operation must retain the full-width zero extension. */
    uint64_t r;
    __asm__ volatile("mov %0, #-1; adds %w0, %w0, #1; mrs %1, nzcv"
                     : "=&r"(r), "=r"(f) :: "cc");
    errors |= r | (f ^ UINT64_C(0x60000000));
}

uint64_t prepare(void)
{
    static const uint64_t v[] = {
        0, 1, 127, 128, 0x7fffffff, 0x80000000, 0xffffffff, 0x100000000,
        INT64_MAX, UINT64_C(1) << 63, UINT64_MAX - 127, UINT64_MAX
    };
    for (unsigned i = 0; i < sizeof(v) / sizeof(*v); i++) {
        for (unsigned j = 0; j < sizeof(v) / sizeof(*v); j++) {
            check(v[i], v[j]);
        }
    }
    uint64_t a = UINT64_C(0x790de92459b6a33c);
    for (unsigned i = 0; i < 4096; i++) {
        uint64_t b = a * UINT64_C(6364136223846793005) + 1;
        check(a, b);
        a = b;
    }
    return 4 * rounds;
}

uint64_t workload(void)
{
    uint64_t a = UINT64_C(0x89abcdef78ff0000), b = UINT64_C(0x7123ab138da17be3);
    uint64_t sum = 0;
    for (unsigned i = 0; i < rounds; i++) {
        __asm__ volatile("adds %0, %0, %1; adc %2, %2, %0; "
                         "subs %w1, %w1, %w0; cinc %2, %2, vs; "
                         "adds %w1, %w1, #128; csel %2, %0, %2, mi; "
                         "subs %0, %0, #1; csinc %2, %2, %1, hi"
                         : "+&r"(a), "+&r"(b), "+&r"(sum) :: "cc");
    }
    return a ^ b ^ sum;
}

int valid(uint64_t result)
{
    return !errors && result == UINT64_C(0xf95f849d);
}
