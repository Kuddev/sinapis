// SPDX-License-Identifier: MIT
#pragma once

extern double exp(double), sqrt(double);

// Accelerate while tracking a finger, then coast with exponential friction.
// The two pieces have equal velocity at release.
static double glide(double phase) {
    const double release = .16, friction = 6;
    double end = release/2 + (1-exp(-friction*(1-release)))/friction;
    double d = phase < release ? phase*phase/(2*release) :
               release/2 + (1-exp(-friction*(phase-release)))/friction;
    return d/end;
}

static double swipe(double elapsed, unsigned pages, double seconds) {
    double cycles = elapsed/seconds;
    unsigned index = (unsigned)cycles;
    double x = index%(2*pages) + glide(cycles-index);
    return x > pages ? 2*pages-x : x;
}

typedef struct {
    double x, y, distance, first;
    int direction;
    unsigned moves, reversals;
} Travel;

static void track(Travel *s, double x, double y, double elapsed) {
    double dx = x-s->x, dy = y-s->y;
    double length = sqrt(dx*dx + dy*dy);
    if (length < .25) return;
    if (!s->moves) s->first = elapsed*1000;
    s->moves++;
    s->distance += length;
    // Hysteresis filters tiny corrections at the end of a fling.
    if (length >= 1) {
        int direction = dx*dx > dy*dy ? (dx > 0 ? 1 : -1) : (dy > 0 ? 2 : -2);
        if (direction == -s->direction) s->reversals++;
        s->direction = direction;
    }
    s->x = x;
    s->y = y;
}
