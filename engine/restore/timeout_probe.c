/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdio.h>
#include <limits.h>
#include "sinapis_timeout.h"
int main(void) {
    printf("%u %u %u\n", sinapis_restore_timeout_ms(10000),
           sinapis_restore_timeout_ms(300000), sinapis_restore_timeout_ms(UINT_MAX));
    return 0;
}
