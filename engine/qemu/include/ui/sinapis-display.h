/* SPDX-License-Identifier: Apache-2.0 */
#ifndef SINAPIS_DISPLAY_H
#define SINAPIS_DISPLAY_H

typedef void (*SinapisDisplayRequest)(void *opaque);
int sinapis_display_register(void *opaque, SinapisDisplayRequest request);
void sinapis_display_unregister(int display);
void sinapis_display_mode(int display, uint32_t width, uint32_t height);
void sinapis_display_invalidate(int display);
bool sinapis_display_watched(int display);
bool sinapis_display_due(int display);
/* Begin/finish run under BQL; the existing render worker converts in between.
 * Finish is required even when rendering failed or the mode changed. */
typedef struct SinapisFrameWrite SinapisFrameWrite;
SinapisFrameWrite *sinapis_display_begin(int display, uint32_t width, uint32_t height);
/* Borrow the exclusive slot until finish, or NULL when scaling is required.
 * On success the renderer must write all rows using the returned pitch. */
uint8_t *sinapis_display_readback(SinapisFrameWrite *write, size_t *stride);
void sinapis_display_convert(SinapisFrameWrite *write, const uint8_t *pixels, size_t stride);
void sinapis_display_finish(int display, SinapisFrameWrite *write, bool present);
#endif
