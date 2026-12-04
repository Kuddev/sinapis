/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_CLOCK_H
#define SINAPIS_CLOCK_H
#include <stdint.h>
#ifdef _WIN32
#include <windows.h>
static uint64_t sinapis_monotonic_ns(void) {
    LARGE_INTEGER ticks, frequency;
    QueryPerformanceCounter(&ticks);
    QueryPerformanceFrequency(&frequency);
    return (uint64_t)(ticks.QuadPart / frequency.QuadPart) * 1000000000ULL +
        (uint64_t)((ticks.QuadPart % frequency.QuadPart) * 1000000000ULL / frequency.QuadPart);
}
#else
#include <time.h>
static uint64_t sinapis_monotonic_ns(void) {
    struct timespec now;
    if (clock_gettime(CLOCK_MONOTONIC, &now) != 0) return 0;
    return (uint64_t)now.tv_sec * 1000000000ULL + (uint64_t)now.tv_nsec;
}
#endif
#endif
