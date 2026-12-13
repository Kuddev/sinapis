// SPDX-License-Identifier: MIT
#include <assert.h>
#include <stdlib.h>
#include "Metrics.h"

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
    return 0;
}
