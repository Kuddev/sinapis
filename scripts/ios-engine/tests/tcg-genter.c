/* SPDX-License-Identifier: MIT
 * Apple GXF at EL1 with the M1 GL1 register bank.
 */
#include <stdint.h>

enum { pairs = 1000000 };

static __attribute__((noinline)) uint64_t run(uint64_t count)
{
    uint64_t completed;

    __asm__ volatile(
        "mov %0, xzr; mov x12, sp\n"
        "adr x10, 1f; msr S3_6_C15_C8_1, x10; isb\n" /* GXF_ENTER_EL1 */
        "adr x11, 3f; b 2f\n"
        "1: cbnz %0, 4f\n"
        /* Check the first entry before taking the short handler loop. */
        "mrs x9, S3_6_C15_C8_0; tbz x9, #0, 5f\n"   /* GXF_STATUS_EL1 */
        "mrs x9, S3_6_C15_C10_5; cmp x9, %2; b.ne 5f\n" /* ESR_GL1 */
        "mrs x9, S3_6_C15_C10_6; cmp x9, x11; b.ne 5f\n" /* ELR_GL1 */
        "mrs x9, S3_6_C15_C10_3; tbz x9, #30, 5f\n" /* SPSR_GL1.Z */
        "cmp sp, x12; b.eq 5f\n"
        "4: add %0, %0, #1\n"
        ".inst 0x00201400\n" /* GEXIT */
        "5: mov %0, #-1\n"
        ".inst 0x00201400\n"
        "2: cmp xzr, xzr\n"
        ".inst 0x00201431\n" /* GENTER X17 */
        "3: b.ne 6f; tbnz %0, #63, 6f\n"
        "subs %1, %1, #1; b.ne 2b\n"
        "mrs x9, S3_6_C15_C8_0; tbnz x9, #0, 6f\n"
        "cmp sp, x12; b.eq 7f\n"
        "6: mov %0, xzr\n"
        "7:"
        : "=&r"(completed), "+&r"(count)
        : "r"(UINT64_C(0xfe010011))
        : "x9", "x10", "x11", "x12", "cc", "memory");
    return completed;
}

uint64_t prepare(void)
{
    run(4);
    return pairs;
}

uint64_t workload(void)
{
    return run(pairs);
}

int valid(uint64_t result)
{
    return result == pairs;
}
