/* SPDX-License-Identifier: MIT
 * Check AArch64 ADCS/SBCS against addition in two half-width limbs.
 */
#include <stdint.h>

enum { rounds = 1 << 19 };
static uint64_t errors;

static void check_result(uint64_t a, uint64_t b, unsigned cin, unsigned bits,
                         int sub, uint64_t result, uint64_t flags)
{
    unsigned half = bits / 2;
    uint64_t low = (UINT64_C(1) << half) - 1;
    uint64_t sign = UINT64_C(1) << (bits - 1);
    b = sub ? ~b : b;
    uint64_t lo = (a & low) + (b & low) + cin;
    uint64_t hi = ((a >> half) & low) + ((b >> half) & low) + (lo >> half);
    uint64_t r = ((hi & low) << half) | (lo & low);
    int v = !!((a ^ r) & ~(a ^ b) & sign);
    uint64_t nzcv = 8 * !!(r & sign) + 4 * !r + 2 * (hi >> half) + v;
    errors |= (result ^ r) | (flags ^ (nzcv << 28));
}

#define CHECK(insn, bits, sub, rhs) do {                                  \
    uint64_t r, f;                                                        \
    __asm__ volatile("cmp %w4, #1; " insn "; mrs %1, nzcv"                \
                     : "=&r"(r), "=r"(f) : "r"(a), "r"(b), "r"(cin)       \
                     : "cc");                                             \
    check_result(a, rhs, cin, bits, sub, r, f);                            \
} while (0)

static void check(uint64_t a, uint64_t b)
{
    for (unsigned cin = 0; cin <= 1; cin++) {
        CHECK("adcs %0, %2, %3", 64, 0, b);
        CHECK("sbcs %0, %2, %3", 64, 1, b);
        CHECK("adcs %w0, %w2, %w3", 32, 0, b);
        CHECK("sbcs %w0, %w2, %w3", 32, 1, b);
        CHECK("sbcs %0, %2, %2", 64, 1, a);
        CHECK("adcs %w0, %w2, wzr", 32, 0, 0);
    }
    /* Known carry with variable inputs, then a fully constant subtraction. */
    uint64_t r, f;
    __asm__ volatile("cmp xzr, xzr; adcs %0, %2, %3; mrs %1, nzcv"
                     : "=&r"(r), "=r"(f) : "r"(a), "r"(b) : "cc");
    check_result(a, b, 1, 64, 0, r, f);
    __asm__ volatile("cmn xzr, xzr; sbcs %w0, wzr, wzr; mrs %1, nzcv"
                     : "=&r"(r), "=r"(f) :: "cc");
    errors |= (r ^ UINT32_MAX) | (f ^ UINT64_C(0x80000000));

    /* A zero first operand must not clear a forwarded carry. */
    __asm__ volatile("adds xzr, %2, %3; sbcs %0, xzr, %2; mrs %1, nzcv"
                     : "=&r"(r), "=r"(f) : "r"(a), "r"(b) : "cc");
    check_result(0, a, a + b < a, 64, 1, r, f);

    /* A load can fault. C must be materialized before its address check. */
    uint64_t loaded;
    __asm__ volatile("subs xzr, %3, %4; ldr %2, [%5]; "
                     "adcs %w0, %w2, %w4; mrs %1, nzcv"
                     : "=&r"(r), "=r"(f), "=&r"(loaded)
                     : "r"(a), "r"(b), "r"(&a), "m"(a) : "cc");
    check_result(a, b, a >= b, 32, 0, r, f);
}

uint64_t prepare(void)
{
    static const uint64_t v[] = {
        0, 1, 127, 128, 0x7fffffff, 0x80000000, 0xffffffff, 0x100000000,
        INT64_MAX, UINT64_C(1) << 63, UINT64_MAX - 1, UINT64_MAX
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
    return 7 * rounds;
}

uint64_t workload(void)
{
    uint64_t a = UINT64_C(0xfeacedcdcafebabe), b = UINT64_C(0xdeadebeefabba001);
    uint64_t c = UINT64_C(0x867177bbeca91007), d = UINT64_C(0xabcacbbeabbade22);
    for (unsigned i = 0; i < rounds; i++) {
        __asm__ volatile("adds %0, %0, %1; adcs %1, %1, %2; "
                         "sbcs %2, %2, %3; sbcs %3, %3, %0; "
                         "adcs %w0, %w0, %w3; sbcs %w1, %w1, %w2; "
                         "adcs %2, %2, %0; adcs %3, %3, %1"
                         : "+&r"(a), "+&r"(b), "+&r"(c), "+&r"(d) :: "cc");
    }
    return a ^ b ^ c ^ d;
}

int valid(uint64_t result)
{
    return !errors && result == UINT64_C(0xd6a6f1bcebe17ede);
}
