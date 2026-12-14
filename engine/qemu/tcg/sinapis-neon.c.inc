/* SPDX-License-Identifier: MIT */
/* Included by tcg-op-vec.c. All register offsets are relative to tcg_env. */
#include "tcg/sinapis-neon.h"

#ifdef SINAPIS_X64_NEON
bool sinapis_neon_available(SinapisNeonLevel required)
{
    static __thread SinapisNeonLevel mode;

    if (!mode) {
        const char *opt = g_getenv("SINAPIS_TCG_NEON");

        if (!g_strcmp0(opt, "0")) {
            mode = SINAPIS_NEON_OFF;
        } else if (!have_avx1 || !have_avx2) {
            mode = SINAPIS_NEON_INTEGER;
        } else if (!g_strcmp0(opt, "table")) {
            /* Keep TBL/TBX and EXT while isolating ZIP/UZP/TRN regressions. */
            mode = SINAPIS_NEON_TABLE;
        } else if (!g_strcmp0(opt, "pixels")) {
            mode = SINAPIS_NEON_PIXELS;
        } else if (!g_strcmp0(opt, "1")) {
            mode = SINAPIS_NEON_ALL;
        } else {
            mode = SINAPIS_NEON_PERMUTE;
        }
    }
    return mode >= required;
}

void sinapis_neon_tbl(TCGArg rd, TCGArg rm, const TCGArg *regs,
                      unsigned count, bool tbx, bool q)
{
    TCGv_vec index = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec out = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec control = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec row = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec bias = tcg_constant_vec(TCG_TYPE_V128, MO_8, 0x70);

    tcg_debug_assert(count >= 1 && count <= 4);
    tcg_gen_ld_vec(index, tcg_env, rm);
    for (unsigned i = 0; i < count; i++) {
        TCGv_vec local = index;

        /* Wrapped subtraction rejects indices below this row. Unsigned
         * saturation sets the PSHUFB zero bit for every local index >= 16
         * and keeps the low nibble intact for the sixteen valid bytes. */
        if (i) {
            tcg_gen_sub_vec(MO_8, control, index,
                            tcg_constant_vec(TCG_TYPE_V128, MO_8, 16 * i));
            local = control;
        }
        tcg_gen_usadd_vec(MO_8, control, local, bias);
        tcg_gen_ld_vec(row, tcg_env, regs[i]);
        vec_gen_op3(INDEX_op_x86_pshufb_vec, MO_8, i ? row : out, row, control);
        if (i) {
            tcg_gen_or_vec(MO_8, out, out, row);
        }
    }
    if (tbx) {
        /* Only out-of-range indices retain the old destination byte. */
        tcg_gen_cmp_vec(TCG_COND_GEU, MO_8, control, index,
                        tcg_constant_vec(TCG_TYPE_V128, MO_8, 16 * count));
        tcg_gen_ld_vec(row, tcg_env, rd);
        tcg_gen_and_vec(MO_8, row, row, control);
        tcg_gen_or_vec(MO_8, out, out, row);
    }
    tcg_gen_stl_vec(out, tcg_env, rd, q ? TCG_TYPE_V128 : TCG_TYPE_V64);
    tcg_temp_free_vec(row);
    tcg_temp_free_vec(control);
    tcg_temp_free_vec(out);
    tcg_temp_free_vec(index);
}

void sinapis_neon_ext(TCGArg rd, TCGArg rn, TCGArg rm, unsigned bytes)
{
    TCGv_vec lo = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec hi = tcg_temp_new_vec(TCG_TYPE_V128);

    tcg_debug_assert(bytes < 16);
    tcg_gen_ld_vec(lo, tcg_env, rn);
    if (bytes) {
        tcg_gen_ld_vec(hi, tcg_env, rm);
        vec_gen_4(INDEX_op_x86_palignr_vec, TCG_TYPE_V128, MO_8,
                  tcgv_vec_arg(lo), tcgv_vec_arg(hi), tcgv_vec_arg(lo), bytes);
    }
    tcg_gen_st_vec(lo, tcg_env, rd);
    tcg_temp_free_vec(hi);
    tcg_temp_free_vec(lo);
}

/* All three permutations coincide when each source has only two lanes. */
static void neon_zip(TCGv_vec a, TCGv_vec b, unsigned esz, bool high, bool q)
{
    TCGOpcode opc = high && q ? INDEX_op_x86_punpckh_vec
                             : INDEX_op_x86_punpckl_vec;

    vec_gen_op3(opc, esz, a, a, b);
    if (high && !q) {
        /* ZIP2.8B takes bytes 4..7 from each source, not bytes 8..15. */
        vec_gen_3(INDEX_op_x86_psrldq_vec, TCG_TYPE_V128, MO_8,
                  tcgv_vec_arg(a), tcgv_vec_arg(a), 8);
    }
}

static void neon_uzp(TCGv_vec a, TCGv_vec b, unsigned esz, bool odd, bool q)
{
    if (esz == MO_32) {
        vec_gen_4(INDEX_op_x86_shufps_vec, TCG_TYPE_V128, esz,
                  tcgv_vec_arg(a), tcgv_vec_arg(a), tcgv_vec_arg(b),
                  odd ? 0xdd : 0x88);
        return;
    }

    /* Isolate the selected half of every pair before PACKUS. The source
     * lies in [0, 255] or [0, 65535], so saturation cannot change it. */
    if (!q) {
        vec_gen_op3(INDEX_op_x86_punpckl_vec, MO_64, a, a, b);
    }
    if (odd) {
        tcg_gen_shri_vec(esz + 1, a, a, 8 << esz);
        if (q) {
            tcg_gen_shri_vec(esz + 1, b, b, 8 << esz);
        }
    } else {
        TCGv_vec mask = tcg_constant_vec(TCG_TYPE_V128, esz + 1,
                                         esz == MO_8 ? 0xff : 0xffff);
        tcg_gen_and_vec(esz + 1, a, a, mask);
        if (q) {
            tcg_gen_and_vec(esz + 1, b, b, mask);
        }
    }
    vec_gen_op3(INDEX_op_x86_packus_vec, esz, a, a, q ? b : a);
}

static void neon_trn(TCGv_vec a, TCGv_vec b, unsigned esz, bool odd)
{
    /* Put the two selected elements in opposite halves of each pair. */
    if (odd) {
        tcg_gen_shri_vec(esz + 1, a, a, 8 << esz);
    } else {
        tcg_gen_shli_vec(esz + 1, b, b, 8 << esz);
    }
    if (esz == MO_8) {
        TCGv_vec keep = odd ? b : a;
        tcg_gen_and_vec(MO_16, keep, keep,
                        tcg_constant_vec(TCG_TYPE_V128, MO_16,
                                         odd ? 0xff00 : 0x00ff));
        tcg_gen_or_vec(MO_8, a, a, b);
    } else {
        vec_gen_4(INDEX_op_x86_blend_vec, TCG_TYPE_V128, esz,
                  tcgv_vec_arg(a), tcgv_vec_arg(a), tcgv_vec_arg(b),
                  esz == MO_16 ? 0xaa : 0x0a);
    }
}

void sinapis_neon_permute(SinapisNeonPermute op, TCGArg rd, TCGArg rn,
                          TCGArg rm, unsigned esz, bool high, bool q)
{
    TCGv_vec a = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec b = tcg_temp_new_vec(TCG_TYPE_V128);

    tcg_debug_assert(esz <= (q ? MO_64 : MO_32));
    tcg_gen_ld_vec(a, tcg_env, rn);
    tcg_gen_ld_vec(b, tcg_env, rm);
    if (op == SINAPIS_NEON_ZIP || esz == (q ? MO_64 : MO_32)) {
        neon_zip(a, b, esz, high, q);
    } else if (op == SINAPIS_NEON_UZP) {
        neon_uzp(a, b, esz, high, q);
    } else {
        neon_trn(a, b, esz, high);
    }
    tcg_gen_stl_vec(a, tcg_env, rd, q ? TCG_TYPE_V128 : TCG_TYPE_V64);
    tcg_temp_free_vec(b);
    tcg_temp_free_vec(a);
}

/* Interleaving with zero widens unsigned lanes. Duplicating a signed
 * lane into both halves then shifting arithmetically propagates its sign. */
static void neon_widen_half(TCGv_vec v, unsigned esz, bool sign, bool top)
{
    TCGv_vec fill = sign ? v : tcg_constant_vec(TCG_TYPE_V128, esz, 0);

    vec_gen_op3(top ? INDEX_op_x86_punpckh_vec : INDEX_op_x86_punpckl_vec,
                esz, v, v, fill);
    if (sign) {
        tcg_gen_sari_vec(esz + 1, v, v, 8 << esz);
    }
}

void sinapis_neon_widen(SinapisNeonWide op, TCGArg rd, TCGArg rn, TCGArg rm,
                        unsigned esz, bool sign, bool top, int idx)
{
    unsigned wide = esz + 1;
    TCGv_vec a = tcg_temp_new_vec(TCG_TYPE_V128);
    TCGv_vec b = tcg_temp_new_vec(TCG_TYPE_V128);

    tcg_debug_assert(esz <= MO_16);
    /* All inputs, including a broadcast lane in Rd, precede the only store. */
    tcg_gen_ld_vec(a, tcg_env, rn);
    if (op != SINAPIS_WIDE_ADDW && op != SINAPIS_WIDE_SUBW) {
        neon_widen_half(a, esz, sign, top);
    }
    if (idx >= 0) {
        tcg_debug_assert(esz == MO_16 && idx < 8);
        tcg_gen_dup_mem_vec(esz, b, tcg_env, rm + (idx << esz));
    } else {
        tcg_gen_ld_vec(b, tcg_env, rm);
    }
    neon_widen_half(b, esz, sign, top);

    switch (op) {
    case SINAPIS_WIDE_ADD:
    case SINAPIS_WIDE_ADDW:
        tcg_gen_add_vec(wide, a, a, b);
        break;
    case SINAPIS_WIDE_SUB:
    case SINAPIS_WIDE_SUBW:
        tcg_gen_sub_vec(wide, a, a, b);
        break;
    case SINAPIS_WIDE_ABD:
    case SINAPIS_WIDE_ABA:
        /* A difference of two narrow inputs fits in a signed wide lane. */
        tcg_gen_sub_vec(wide, a, a, b);
        tcg_gen_abs_vec(wide, a, a);
        break;
    case SINAPIS_WIDE_MUL:
    case SINAPIS_WIDE_MLA:
    case SINAPIS_WIDE_MLS:
        tcg_gen_mul_vec(wide, a, a, b);
        break;
    default:
        g_assert_not_reached();
    }
    if (op == SINAPIS_WIDE_MLA || op == SINAPIS_WIDE_ABA) {
        tcg_gen_ld_vec(b, tcg_env, rd);
        tcg_gen_add_vec(wide, a, b, a);
    } else if (op == SINAPIS_WIDE_MLS) {
        tcg_gen_ld_vec(b, tcg_env, rd);
        tcg_gen_sub_vec(wide, a, b, a);
    }
    tcg_gen_st_vec(a, tcg_env, rd);
    tcg_temp_free_vec(b);
    tcg_temp_free_vec(a);
}
#endif
