/* SPDX-License-Identifier: LGPL-2.1-or-later
 * Sinapis virtual USB transport; protocol from vphone-linux (MIT), see NOTICE.
 */
#ifndef SINAPIS_VUSB_H
#define SINAPIS_VUSB_H
#include <stdint.h>
#include <stddef.h>
typedef struct sinapis_vusb sinapis_vusb;
enum { SINAPIS_USB_IO=-1, SINAPIS_USB_TIMEOUT=-2, SINAPIS_USB_STALL=-3, SINAPIS_USB_RESET=-4, SINAPIS_USB_INVALID=-5 };
/* Only numeric IPv4 loopback endpoints (127.0.0.1:port) are admitted. */
int sinapis_vusb_open(sinapis_vusb **out, const char *endpoint, unsigned timeout_ms);
void sinapis_vusb_close(sinapis_vusb *usb);
int sinapis_vusb_reset(sinapis_vusb *usb, unsigned timeout_ms);
int sinapis_vusb_control(sinapis_vusb *usb, uint8_t type, uint8_t request, uint16_t value, uint16_t index, unsigned char *data, uint16_t length, unsigned timeout_ms);
int sinapis_vusb_bulk(sinapis_vusb *usb, uint8_t endpoint, unsigned char *data, int length, int *transferred, unsigned timeout_ms);
int sinapis_vusb_string(sinapis_vusb *usb, uint8_t index, char *out, size_t capacity, unsigned timeout_ms);
#endif
