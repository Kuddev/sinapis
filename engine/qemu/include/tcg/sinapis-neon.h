/* SPDX-License-Identifier: MIT */
#ifndef TCG_SINAPIS_NEON_H
#define TCG_SINAPIS_NEON_H

#include "tcg/tcg.h"

typedef enum SinapisNeonPermute {
    SINAPIS_NEON_ZIP,
    SINAPIS_NEON_UZP,
    SINAPIS_NEON_TRN,
} SinapisNeonPermute;

typedef enum SinapisNeonWide {
    SINAPIS_WIDE_SCALAR,
    SINAPIS_WIDE_ADD,
    SINAPIS_WIDE_SUB,
    SINAPIS_WIDE_ADDW,
    SINAPIS_WIDE_SUBW,
    SINAPIS_WIDE_MUL,
    SINAPIS_WIDE_MLA,
    SINAPIS_WIDE_MLS,
    SINAPIS_WIDE_ABD,
    SINAPIS_WIDE_ABA,
} SinapisNeonWide;

#if defined(__x86_64__) && !defined(__ILP32__) && !defined(CONFIG_TCG_INTERPRETER)
#define SINAPIS_X64_NEON
typedef enum SinapisNeonLevel {
    SINAPIS_NEON_OFF = 1,
    SINAPIS_NEON_INTEGER,
    SINAPIS_NEON_TABLE,
    SINAPIS_NEON_PERMUTE,
    SINAPIS_NEON_ALL,
    SINAPIS_NEON_PIXELS,
} SinapisNeonLevel;

bool sinapis_neon_available(SinapisNeonLevel required);
void sinapis_neon_widen(SinapisNeonWide op, TCGArg rd, TCGArg rn, TCGArg rm,
                        unsigned esz, bool sign, bool top, int idx);
void sinapis_neon_tbl(TCGArg rd, TCGArg rm, const TCGArg *regs,
                      unsigned count, bool tbx, bool q);
void sinapis_neon_ext(TCGArg rd, TCGArg rn, TCGArg rm, unsigned bytes);
void sinapis_neon_permute(SinapisNeonPermute op, TCGArg rd, TCGArg rn,
                          TCGArg rm, unsigned esz, bool high, bool q);
#endif
#endif
