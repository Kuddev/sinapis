/* SPDX-License-Identifier: MIT */
/* Guest-only probe of both ends of the IOSurface mapper's valid slot range. */
.text
.global _start
_start:
    mov x2, #0
    mov x0, #0x30210000
    mov x1, #0x70100000       /* one 1024-entry ring */
    add x3, x1, #4, lsl #12   /* descriptor table */
    add x4, x1, #8, lsl #12   /* descriptor pages */
    add x5, x1, #12, lsl #12
    add x6, x1, #16, lsl #12  /* page tables */
    add x7, x1, #20, lsl #12
    add x8, x1, #24, lsl #12  /* two surfaces */
    add x9, x1, #28, lsl #12
    mov x10, #0x70200000      /* signal byte */
    .macro pte reg, pa, offset
        lsr w11, \reg, #12
        orr w11, w11, #1
        str w11, [\pa, #\offset]
    .endm
    pte w4, x3, 0
    pte w5, x3, 2044
    pte w8, x6, 0
    pte w9, x7, 0
    add x4, x4, #0x400
    add x5, x5, #3, lsl #12
    add x5, x5, #0xc00
    pte w6, x4, 0
    pte w7, x5, 0
    .macro descriptor base
        mov w11, #0x5241
        movk w11, #0x4247, lsl #16
        str w11, [\base, #4]
        mov x11, #0x4000
        str x11, [\base, #24]
        mov x11, #64
        str x11, [\base, #32]
        mov x11, #32
        str x11, [\base, #40]
        mov x11, #256
        str x11, [\base, #48]
        mov x11, #4
        movk x11, #0x101, lsl #32
        str x11, [\base, #56]
    .endm
    descriptor x4
    descriptor x5
    .macro command offset, cmd, id
        mov x11, #\cmd
        movk x11, #\id, lsl #32
        mov x12, #0x5555
        stp x11, x12, [x1, #\offset]
    .endm
    command 0, 1, 1
    command 16, 1, 8191
    command 32, 3, 1
    command 48, 3, 8191
    command 64, 2, 1
    command 80, 2, 8191
    dsb sy
    mov w11, #1
    str w11, [x0, #0x1030]
    str w1, [x0, #0x1000]
    mov w11, #1024
    str w11, [x0, #0x1008]
    str w3, [x0, #0x1010]
    .macro run count
        dsb sy
        mov w11, #\count
        str w11, [x0, #0x1018]
1:      ldr w12, [x0, #0x1020]
        cmp w12, w11
        b.ne 1b
        dsb sy
    .endm
    run 2
    ldr w14, [x1, #8]
    ldr w15, [x1, #24]
    orr w11, w14, w15
    cbnz w11, map_error
    ldr w11, [x4]
    tbz w11, #1, map_error
    ldr w11, [x5]
    tbz w11, #1, map_error
    mov x2, #1
1:  ldrb w11, [x10]
    cbz w11, 1b
    ldr w16, [x0, #0x1000]
    ldr w17, [x0, #0x1008]
    ldr w18, [x0, #0x1010]
    ldr w19, [x0, #0x1018]
    ldr w20, [x0, #0x1020]
    ldr w21, [x0, #0x1030]
    cmp w16, w1
    b.ne reg_error
    cmp w17, #1024
    b.ne reg_error
    cmp w18, w3
    b.ne reg_error
    cmp w19, #2
    b.ne reg_error
    cmp w20, #2
    b.ne reg_error
    cmp w21, #1
    b.ne reg_error
    run 4
    ldr w22, [x1, #40]
    ldr w23, [x1, #56]
    orr w11, w22, w23
    cbnz w11, test_error
    ldr x11, [x8, #8]
    cmp x11, #8
    b.ne pattern_error
    ldr x11, [x9, #8]
    cmp x11, #8
    b.ne pattern_error
    run 6
    ldr w24, [x1, #72]
    ldr w25, [x1, #88]
    orr w11, w24, w25
    cbnz w11, unmap_error
    ldr w11, [x4]
    tbnz w11, #1, unmap_error
    ldr w11, [x5]
    tbnz w11, #1, unmap_error
    /* Leave the same six register values with both mappings gone. */
    str w1, [x0, #0x1000]
    mov w11, #2
    str w11, [x0, #0x1018]
    str w11, [x0, #0x1020]
    mov w11, #1024
    str w11, [x0, #0x1008]
    mov x2, #2
    b end
map_error:
    mov x2, #11
    b end
reg_error:
    mov x2, #12
    b end
test_error:
    mov x2, #13
    b end
pattern_error:
    mov x2, #14
    b end
unmap_error:
    mov x2, #15
end:
    wfi
    b end
