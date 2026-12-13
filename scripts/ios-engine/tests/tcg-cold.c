/* SPDX-License-Identifier: MIT */
/* First execution of short A64 functions with memory and conditional exits. */
#include <stdint.h>

enum { functions = 8192 };
typedef uint64_t (*Target)(uint64_t *cell);
extern const uint8_t cold_targets[];

__asm__(
    ".pushsection .text.targets,\"ax\"\n"
    ".balign 32\n"
    "cold_targets:\n"
    ".set index, 0\n"
    ".rept 8192\n"
    "  ldr x1, [x0]\n"
    "  mov x2, #index\n"
    "  add x1, x1, #13\n"
    "  str x1, [x0]\n"
    "  tbz x2, #0, 1f\n"
    "  eor x1, x1, x2\n"
    "1: mov x0, x1\n"
    "  ret\n"
    "  .set index, index + 1\n"
    ".endr\n"
    ".popsection\n");

uint64_t prepare(void)
{
    return functions;
}

uint64_t workload(void)
{
    uint64_t sum = 0, errors = 0;
    for (unsigned i = 0; i < functions; i++) {
        unsigned id = (i * 4051u) & (functions - 1);
        Target f = (Target)(cold_targets + 32 * id);
        uint64_t cell = id;
        uint64_t result = f(&cell);
        errors |= cell ^ (id + 13);
        errors |= result ^ ((id + 13) ^ ((id & 1) ? id : 0));
        sum += result;
    }
    return errors ? UINT64_MAX : sum;
}

int valid(uint64_t sum)
{
    return sum == 17428480;
}
