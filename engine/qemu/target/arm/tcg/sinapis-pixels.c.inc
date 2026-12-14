/* SPDX-License-Identifier: LGPL-2.1-or-later */
/* Included by helper-a64.c on x86-64 system builds. */
#include <emmintrin.h>

/* As in the generated SoftMMU fast path, require a hit with every flag
 * clear. Never fill on a miss: a subpage mapping can cover just one byte. */
static uint8_t *pixel_ram(CPUARMState *env, uint64_t addr, int midx,
                          bool store, unsigned bytes)
{
    CPUTLBDescFast *fast = cpu_tlb_fast(env_cpu(env), midx);
    uintptr_t index = (addr >> TARGET_PAGE_BITS) &
                      (fast->mask >> CPU_TLB_ENTRY_BITS);
    CPUTLBEntry *entry = &fast->table[index];
    MMUAccessType access = store ? MMU_DATA_STORE : MMU_DATA_LOAD;

    if (unlikely((addr & ~TARGET_PAGE_MASK) > TARGET_PAGE_SIZE - bytes ||
                 qatomic_read(&entry->addr_idx[access]) != (addr & TARGET_PAGE_MASK))) {
        return NULL;
    }
    return (uint8_t *)(entry->addend + addr);
}

static inline __m128i pixel_even(__m128i a, __m128i b)
{
    __m128i mask = _mm_set1_epi16(255);

    return _mm_packus_epi16(_mm_and_si128(a, mask), _mm_and_si128(b, mask));
}

static inline __m128i pixel_odd(__m128i a, __m128i b)
{
    return _mm_packus_epi16(_mm_srli_epi16(a, 8), _mm_srli_epi16(b, 8));
}

void HELPER(sinapis_pixels)(CPUARMState *env, uint64_t addr,
                             uint32_t rt, uint32_t midx, uint32_t flags)
{
    bool q = flags & 1;
    bool store = flags & 2;
    unsigned lanes = q ? 16 : 8;
    uint8_t *ram = pixel_ram(env, addr, midx, store, lanes * 4);
    uint8_t *reg[4];

    for (int c = 0; c < 4; c++) {
        reg[c] = (uint8_t *)aa64_vfp_qreg(env, (rt + c) % 32);
    }
    if (unlikely(!ram)) {
        /* Keep per-byte access order and partial register updates for
         * page crossings, faults, watchpoints, MMIO and dirty tracking. */
        uintptr_t ra = GETPC();

        for (unsigned i = 0; i < lanes; i++) {
            for (unsigned c = 0; c < 4; c++, addr++) {
                if (store) {
                    cpu_stb_mmuidx_ra(env, addr, reg[c][i], midx, ra);
                } else {
                    reg[c][i] = cpu_ldub_mmuidx_ra(env, addr, midx, ra);
                }
            }
        }
    } else if (store) {
        __m128i a = _mm_loadu_si128((const __m128i *)reg[0]);
        __m128i b = _mm_loadu_si128((const __m128i *)reg[1]);
        __m128i c = _mm_loadu_si128((const __m128i *)reg[2]);
        __m128i d = _mm_loadu_si128((const __m128i *)reg[3]);
        __m128i ab = _mm_unpacklo_epi8(a, b);
        __m128i cd = _mm_unpacklo_epi8(c, d);

        _mm_storeu_si128((__m128i *)ram, _mm_unpacklo_epi16(ab, cd));
        _mm_storeu_si128((__m128i *)(ram + 16), _mm_unpackhi_epi16(ab, cd));
        if (q) {
            ab = _mm_unpackhi_epi8(a, b);
            cd = _mm_unpackhi_epi8(c, d);
            _mm_storeu_si128((__m128i *)(ram + 32), _mm_unpacklo_epi16(ab, cd));
            _mm_storeu_si128((__m128i *)(ram + 48), _mm_unpackhi_epi16(ab, cd));
        }
    } else {
        __m128i a = _mm_loadu_si128((const __m128i *)ram);
        __m128i b = _mm_loadu_si128((const __m128i *)(ram + 16));
        __m128i c = q ? _mm_loadu_si128((const __m128i *)(ram + 32)) : _mm_setzero_si128();
        __m128i d = q ? _mm_loadu_si128((const __m128i *)(ram + 48)) : _mm_setzero_si128();
        __m128i ac0 = pixel_even(a, b);
        __m128i bd0 = pixel_odd(a, b);
        __m128i ac1 = pixel_even(c, d);
        __m128i bd1 = pixel_odd(c, d);

        _mm_storeu_si128((__m128i *)reg[0], pixel_even(ac0, ac1));
        _mm_storeu_si128((__m128i *)reg[1], pixel_even(bd0, bd1));
        _mm_storeu_si128((__m128i *)reg[2], pixel_odd(ac0, ac1));
        _mm_storeu_si128((__m128i *)reg[3], pixel_odd(bd0, bd1));
    }
}
