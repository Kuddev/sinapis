/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_TIMEOUT_H
#define SINAPIS_TIMEOUT_H
#include <limits.h>
#include <stdlib.h>

/* Match vphone-linux's TCG boot allowance, with bounded numeric overrides. */
static inline unsigned int sinapis_restore_timeout_ms(unsigned int ms)
{
    const char *value = getenv("VPHONE_RESTORE_TIMEOUT_SCALE");
    unsigned int scale = 10;
    if (value && *value) {
        unsigned int parsed = 0;
        const char *p = value;
        while (*p >= '0' && *p <= '9' && parsed <= 100) {
            parsed = parsed * 10 + (unsigned int)(*p++ - '0');
        }
        if (!*p && parsed >= 1 && parsed <= 100) scale = parsed;
    }
    return ms > UINT_MAX / scale ? UINT_MAX : ms * scale;
}
#endif
