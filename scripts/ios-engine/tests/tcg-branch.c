/* SPDX-License-Identifier: MIT */
#include <stdint.h>

enum { targets = 8192, passes = 512 };
static int warmed;
extern const uint8_t branch_targets[];
typedef uint64_t (*Target)(void);

/* Use the first KiB of each target page to avoid intra-page hash aliases. */
#ifdef TCG_APPLE
#define PAGE_BYTES 16384
#else
#define PAGE_BYTES 4096
#endif
#define STRINGIFY_N(n) #n
#define STRINGIFY(n) STRINGIFY_N(n)
__asm__(
    ".pushsection .text.targets,\"ax\"\n"
    ".balign " STRINGIFY(PAGE_BYTES) "\n"
    "branch_targets:\n"
    ".set target_id, 0\n"
    ".rept 64\n"
    "  .rept 128\n"
    "    mov x0, #target_id\n"
    "    ret\n"
    "    .set target_id, target_id + 1\n"
    "  .endr\n"
    "  .space " STRINGIFY(PAGE_BYTES) " - 1024\n"
    ".endr\n"
    ".popsection\n");

static __attribute__((noinline)) uint64_t dispatch(unsigned calls)
{
    uint64_t sum = 0, errors = 0;
    for (unsigned i = 0; i < calls; i++) {
        /* Odd stride visits every target once per pass at one BLR site. */
        unsigned id = (i * 4051u) & (targets - 1);
        unsigned offset = (id / 128) * PAGE_BYTES + (id % 128) * 8;
        Target target = (Target)(branch_targets + offset);
        uint64_t actual = target();
        errors |= actual ^ id;
        sum += actual;
    }
    return errors ? UINT64_MAX : sum;
}

uint64_t prepare(void)
{
    warmed = dispatch(targets) == targets * (targets - 1) / 2;
    return targets * passes;
}

uint64_t workload(void)
{
    return dispatch(targets * passes);
}

int valid(uint64_t result)
{
    return warmed && result == (uint64_t)passes * targets * (targets - 1) / 2;
}
