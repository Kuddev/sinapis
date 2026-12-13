/* SPDX-License-Identifier: MIT */
#include <stdint.h>

#ifndef TCG_BRANCH_PASSES
#define TCG_BRANCH_PASSES 512
#endif
#ifndef TCG_BRANCH_PAGES
#define TCG_BRANCH_PAGES 64
#endif
enum { targets = TCG_BRANCH_PAGES * 128, passes = TCG_BRANCH_PASSES };
static int warmed;
extern const uint8_t branch_targets[];
typedef uint64_t (*Target)(void);

/* Each layout uses 128 functions per page. The spread layout exercises
 * all 16 KiB of a code page. */
#ifdef TCG_APPLE
#define PAGE_BYTES 16384
#else
#define PAGE_BYTES 4096
#endif
#ifdef TCG_BRANCH_COLLIDE
/* At 16 KiB, offsets x and x ^ 0x888 fold to the same instruction
 * slot. The two groups live 2 KiB apart, with distinct return values. */
#define GROUPS 2
#define FUNCTIONS 64
#define GROUP_BYTES 2048
#elif defined(TCG_BRANCH_SPREAD)
#define GROUPS 16
#define FUNCTIONS 8
#define GROUP_BYTES 1024
#else
#define GROUPS 1
#define FUNCTIONS 128
#define GROUP_BYTES PAGE_BYTES
#endif
#define STRINGIFY_N(n) #n
#define STRINGIFY(n) STRINGIFY_N(n)
__asm__(
    ".pushsection .text.targets,\"ax\"\n"
    ".balign " STRINGIFY(PAGE_BYTES) "\n"
    "branch_targets:\n"
    ".set target_id, 0\n"
    ".rept " STRINGIFY(TCG_BRANCH_PAGES) "\n"
    "  .rept " STRINGIFY(GROUPS) "\n"
    "  .rept " STRINGIFY(FUNCTIONS) "\n"
    "    mov x0, #target_id\n"
    "    ret\n"
    "    .set target_id, target_id + 1\n"
    "  .endr\n"
    "  .space " STRINGIFY(GROUP_BYTES) " - 8 * " STRINGIFY(FUNCTIONS) "\n"
    "  .endr\n"
#ifdef TCG_BRANCH_COLLIDE
    "  .space " STRINGIFY(PAGE_BYTES) " - 2 * " STRINGIFY(GROUP_BYTES) "\n"
#endif
    ".endr\n"
    ".popsection\n");

static __attribute__((noinline)) uint64_t dispatch(unsigned calls)
{
    uint64_t sum = 0, errors = 0;
    for (unsigned i = 0; i < calls; i++) {
#ifdef TCG_BRANCH_MONO
        unsigned id = 1;
#else
        /* Odd stride visits every target once per pass at one BLR site. */
        unsigned id = (i * 4051u) & (targets - 1);
#endif
#ifdef TCG_BRANCH_COLLIDE
        unsigned offset = (id / 128) * PAGE_BYTES + (id % 64) * 8;
        if (id & 64) {
            offset ^= 0x888;
            id ^= 17;
        }
#else
        unsigned offset = (id / FUNCTIONS) * GROUP_BYTES + (id % FUNCTIONS) * 8;
#endif
        Target target = (Target)(branch_targets + offset);
        /* Keep the single-target control indirect as well. */
        __asm__ volatile("" : "+r"(target));
        uint64_t actual = target();
        errors |= actual ^ id;
        sum += actual;
    }
    return errors ? UINT64_MAX : sum;
}

static uint64_t expected(unsigned sweeps)
{
#ifdef TCG_BRANCH_MONO
    return (uint64_t)sweeps * targets;
#else
    return (uint64_t)sweeps * targets * (targets - 1) / 2;
#endif
}

uint64_t prepare(void)
{
    warmed = dispatch(targets) == expected(1);
    return targets * passes;
}

uint64_t workload(void)
{
    return dispatch(targets * passes);
}

int valid(uint64_t result)
{
    return warmed && result == expected(passes);
}
