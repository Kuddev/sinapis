// SPDX-License-Identifier: MIT
#include <assert.h>
#include <stdlib.h>
#include "Metrics.h"
#include "Motion.h"

int main(void)
{
    assert(cpuMS(0, 1234) == -1 && cpuMS(30, 29) == -1);
    assert(cpuMS(11, 11) == 0 && cpuMS(11, 2500011) == 2.5);
    Series s = {0};
    record(&s, -1);
    assert(!s.count && rankMS(&s, 95) == 0);
    for (int i = 100; i >= 1; --i) record(&s, i);
    summarize(&s);
    assert(s.count == 100 && s.total == 5050 && s.maximum == 100);
    assert(rankMS(&s, 50) == 50 && rankMS(&s, 95) == 95);
    assert(s.over33 == 67 && !s.over100);
    record(&s, 300);
    summarize(&s);
    assert(s.over100 == 1 && rankMS(&s, 95) == 96);
    while (s.count < MaxSamples) record(&s, 0);
    record(&s, 999);
    assert(s.count == MaxSamples && s.maximum == 300 && s.total == 5350);

    const unsigned count = 1 << 20;
    uint32_t *nodes = malloc(count * sizeof(*nodes));
    assert(nodes);
    for (unsigned i = 0; i < count; ++i) {
        nodes[i] = (1664525u * i + 1013904223u) & (count - 1);
    }
    assert(chase(nodes, 0, count) == 0 && chase(nodes, 0, count / 2) != 0);
    assert(mix(1, 1) == 270369 && mix(1, 65536) != 1);
    free(nodes);
    assert(glide(0) == 0 && glide(1) == 1);
    double previous = 0;
    for (int i = 1; i <= 1000; i++) {
        double p = glide(i/1000.);
        assert(p > previous && p <= 1 && p-previous < .005);
        previous = p;
    }
    assert(glide(.08)*4 == glide(.16));
    assert(glide(.8)-glide(.7) < glide(.3)-glide(.2));
    for (int i = 0; i <= 8; i++) {
        assert(swipe(i*.75, 4, .75) == (i <= 4 ? i : 8-i));
    }
    assert(swipe(1.5, 1, 1.5) == 1 && swipe(3, 1, 1.5) == 0);
    Travel travel = {.first = -1};
    track(&travel, .1, .1, .01);
    assert(travel.moves == 0 && travel.first == -1);
    track(&travel, 30, 40, .5);
    track(&travel, 30, 40, .6);
    track(&travel, 0, 0, .7);
    assert(travel.moves == 2 && travel.first == 500);
    assert(travel.distance == 100 && travel.reversals == 1);
    track(&travel, -12, 0, .8);
    track(&travel, 12, 0, .9);
    assert(travel.distance == 136 && travel.reversals == 2);
    return 0;
}
