/* SPDX-License-Identifier: MIT */
/* AArch64 byte sums with and without widening, including Dn/Dd aliasing. */
#include <stdint.h>

enum { rounds = 1 << 17 };
static _Alignas(16) uint8_t bytes[16];
static _Alignas(16) uint16_t output[6][8];
static unsigned errors;

static uint64_t reference(unsigned lanes)
{
    unsigned sum = 0;
    int signed_sum = 0;
    for (unsigned i = 0; i < lanes; i++) {
        sum += bytes[i];
        signed_sum += (int8_t)bytes[i];
    }
    return (sum & 255) | ((uint64_t)sum << 16) |
           ((uint64_t)(uint16_t)signed_sum << 32);
}

#define CHECK(OP, DST, LANES, FIELD) do { \
    __asm__ volatile(".arch_extension simd\n" \
                     "ldr q0, [%0]\n" \
                     #OP " " #DST "0, v0." #LANES "b\n" \
                     "str q0, [%1]" \
                     :: "r"(bytes), "r"(output) : "v0", "memory"); \
    errors |= output[0][0] ^ (uint16_t)(reference(LANES) >> (16 * FIELD)); \
    for (unsigned k = 1; k < 8; k++) { \
        errors |= output[0][k]; \
    } \
} while (0)

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    for (unsigned seed = 0; seed < 512; seed++) {
        for (unsigned j = 0; j < 16; j++) {
            bytes[j] = seed < 256 ? seed : seed + 73 * j;
        }
        CHECK(addv, b, 8, 0);
        CHECK(uaddlv, h, 8, 1);
        CHECK(saddlv, h, 8, 2);
        CHECK(addv, b, 16, 0);
        CHECK(uaddlv, h, 16, 1);
        CHECK(saddlv, h, 16, 2);
    }
    for (unsigned j = 0; j < 16; j++) {
        bytes[j] = 131 + 13 * j;
    }
    return 6 * rounds;
}

uint64_t workload(void)
{
    unsigned n = rounds;
    __asm__ volatile(".arch_extension simd\n"
                     "ldr q0, [%1]\n"
                     "1: addv b1, v0.8b\n"
                     "uaddlv h2, v0.8b\n"
                     "saddlv h3, v0.8b\n"
                     "addv b4, v0.16b\n"
                     "uaddlv h5, v0.16b\n"
                     "saddlv h6, v0.16b\n"
                     "subs %w0, %w0, #1\n"
                     "b.ne 1b\n"
                     "stp q1, q2, [%2]\n"
                     "stp q3, q4, [%2, #32]\n"
                     "stp q5, q6, [%2, #64]"
                     : "+&r"(n) : "r"(bytes), "r"(output)
                     : "v0", "v1", "v2", "v3", "v4", "v5", "v6", "cc", "memory");
    uint64_t sum = 0;
    for (unsigned i = 0; i < 6; i++) {
        sum = sum * 257 + output[i][0];
    }
    return sum;
}

int valid(uint64_t sum)
{
    uint64_t expected = 0;
    for (unsigned i = 0; i < 6; i++) {
        uint64_t ref = reference(i < 3 ? 8 : 16);
        uint16_t lane = ref >> (16 * (i % 3));
        errors |= output[i][0] ^ lane;
        for (unsigned j = 1; j < 8; j++) {
            errors |= output[i][j];
        }
        expected = expected * 257 + lane;
    }
    return !errors && expected == sum;
}
