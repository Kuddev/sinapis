/* SPDX-License-Identifier: MIT */
/* Force load and store misses on a data page separate from code and stack. */
#include <stdint.h>

enum { rounds = 256 };
static _Alignas(16384) volatile union {
    uint8_t b;
    uint16_t h;
    uint32_t w;
    uint64_t x[2];
} slot;

static inline void flush(void)
{
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
}

uint64_t prepare(void)
{
    uint64_t access;
    __asm__ volatile("mrs %0, cpacr_el1" : "=r"(access));
    __asm__ volatile("msr cpacr_el1, %0; isb" :: "r"(access | (3u << 20)) : "memory");
    return 10 * rounds;
}

/* Verify narrow stores with a wide read so matching load/store mistakes
 * cannot cancel. Nonzero upper bytes also expose a load that's too wide. */
#define CHECK_SCALAR(member, mask) do {                              \
    slot.x[0] = ~value;                                              \
    flush();                                                         \
    slot.member = value;                                             \
    flush();                                                         \
    errors |= slot.member ^ (value & (mask));                        \
    errors |= slot.x[0] ^ (~value ^ (mask));                         \
    errors |= slot.x[1] ^ guard;                                     \
} while (0)

uint64_t workload(void)
{
    uint64_t errors = 0;
    for (unsigned i = 0; i < rounds; i++) {
        uint64_t value = UINT64_C(0x32c571b86a9de000) + i;
        uint64_t guard = UINT64_C(0x15672bb4ea390000) - i;
        uint64_t lo, hi;
        slot.x[1] = guard;
        CHECK_SCALAR(b, UINT8_MAX);
        CHECK_SCALAR(h, UINT16_MAX);
        CHECK_SCALAR(w, UINT32_MAX);
        CHECK_SCALAR(x[0], UINT64_MAX);

        /* Both halves must change on the 16-byte store. */
        slot.x[0] = ~value;
        slot.x[1] = ~guard;
        flush();
        __asm__ volatile(".arch_extension simd\n"
                         "fmov d0, %0; ins v0.d[1], %1; str q0, [%2]"
                         :: "r"(value), "r"(guard), "r"(&slot) : "v0", "memory");
        flush();
        __asm__ volatile(".arch_extension simd\n"
                         "ldr q0, [%2]; fmov %0, d0; umov %1, v0.d[1]"
                         : "=r"(lo), "=r"(hi) : "r"(&slot) : "v0", "memory");
        errors |= (lo ^ value) | (hi ^ guard);
        errors |= (slot.x[0] ^ value) | (slot.x[1] ^ guard);
    }
    return errors;
}

int valid(uint64_t result)
{
    return result == 0;
}
