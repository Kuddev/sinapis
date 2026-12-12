/* SPDX-License-Identifier: GPL-2.0-or-later */
#ifndef QEMU_SINAPIS_SHADOW_TCG_H
#define QEMU_SINAPIS_SHADOW_TCG_H

/* Experimental system emulator builds only. No code in production builds. */
#if defined(SINAPIS_TCG_SHADOW) && defined(CONFIG_TCG) && \
    defined(__x86_64__) && !defined(__ILP32__) && \
    (defined(CONFIG_WIN32) || defined(CONFIG_LINUX))
#define SINAPIS_SHADOW_PROBE
void sinapis_tcg_shadow_register(MemoryRegion *ram, unsigned ap_count);
#endif
#endif
