/* SPDX-License-Identifier: MIT */
#ifndef TCG_SINAPIS_NEON_H
#define TCG_SINAPIS_NEON_H

#include "tcg/tcg.h"

#if defined(__x86_64__) && !defined(__ILP32__) && !defined(CONFIG_TCG_INTERPRETER)
#define SINAPIS_X64_NEON
bool sinapis_neon_available(void);
void sinapis_neon_tbl(TCGArg rd, TCGArg rm, const TCGArg *regs,
                      unsigned count, bool tbx, bool q);
void sinapis_neon_ext(TCGArg rd, TCGArg rn, TCGArg rm, unsigned bytes);
#endif
#endif
