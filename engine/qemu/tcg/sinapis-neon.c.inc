/* SPDX-License-Identifier: MIT */
/* Included by tcg-op-vec.c. All register offsets are relative to tcg_env. */
#include "tcg/sinapis-neon.h"

#ifdef SINAPIS_X64_NEON
bool sinapis_neon_available(void)
{
    return have_avx1 && have_avx2;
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
#endif
