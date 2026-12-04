/* SPDX-License-Identifier: Apache-2.0 */
#ifndef SINAPIS_DISPLAY_H
#define SINAPIS_DISPLAY_H

typedef void (*SinapisDisplayRequest)(void *opaque);
int sinapis_display_register(void *opaque, SinapisDisplayRequest request);
void sinapis_display_unregister(int display);
void sinapis_display_mode(int display, uint32_t width, uint32_t height);
bool sinapis_display_watched(int display);
bool sinapis_display_due(int display);
void sinapis_display_publish(int display, const uint8_t *pixels, uint32_t stride,
                            uint32_t width, uint32_t height);
#endif
