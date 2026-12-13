// SPDX-License-Identifier: MIT
#pragma once
#include <stdint.h>

// Fixed storage bounds the observer cost even if the device publishes at 120 Hz.
enum { MaxSamples = 4096 };
typedef struct {
    unsigned count, over33, over100;
    double values[MaxSamples], total, maximum;
} Series;

// CPU clocks are sampled only at scene boundaries.
static double cpuMS(uint64_t start, uint64_t end)
{
    return start && end >= start ? (end - start) / 1000000.0 : -1;
}

static void record(Series *s, double ms)
{
    if (ms < 0 || s->count == MaxSamples) return;
    s->values[s->count++] = ms;
    s->total += ms;
    s->over33 += ms > 33;
    s->over100 += ms > 100;
    if (ms > s->maximum) s->maximum = ms;
}

static int compare(const void *a, const void *b)
{
    double x = *(const double *)a, y = *(const double *)b;
    return (x > y) - (x < y);
}

static void summarize(Series *s)
{
    qsort(s->values, s->count, sizeof(double), compare);
}

static double rankMS(const Series *s, unsigned percentile)
{
    return s->count ? s->values[(s->count * percentile - 1) / 100] : 0;
}

// Iterate a dependency chain over a power-of-two working set. The LCG has
// full period over 2^k. Index i is also the next load's input.
static uint32_t chase(const uint32_t *nodes, uint32_t cursor, unsigned steps)
{
    while (steps--) cursor = nodes[cursor];
    return cursor;
}

static uint32_t mix(uint32_t v, unsigned count)
{
    while (count--) {
        v ^= v << 13;
        v ^= v >> 17;
        v ^= v << 5;
    }
    return v;
}
