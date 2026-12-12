/* SPDX-License-Identifier: MIT
 * A64 virt-board RAM sentinel. The host changes it over PL011 and queries it
 * again after restoring a live snapshot, while the guest is running.
 */
#include <stdint.h>

static volatile uint32_t marker;

void test_main(void)
{
    volatile uint32_t *uart = (volatile uint32_t *)0x09000000;
    for (;;) {
        while (uart[6] & 0x10) {}
        uint8_t command = *uart;
        if (command != '?') {
            marker = command;
        }
        while (uart[6] & 0x20) {}
        *uart = marker;
    }
}
