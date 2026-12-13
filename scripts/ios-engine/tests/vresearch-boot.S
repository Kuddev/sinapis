/* SPDX-License-Identifier: MIT */
/* Standalone test ROMs for the AP and SEP. X2 is a live progress counter.
 * An I/O failure halts the corresponding CPU at the error label. */
.text
.global _start
_start:
    mov x2, #0
    mov x3, #0x30250000
#ifdef SEP
    mov x8, #0x30020000
    mov w9, #0x51
    str w9, [x8, #0x400]
    mov x10, #0x04000000
    str w9, [x10]
    /* Leave a reply in the AP mailbox for the entire save and load. */
    str w9, [x3, #0x200]
    str wzr, [x3, #0x20c]
1:
    ldr w11, [x8, #0x400]
    cmp w11, w9
    b.ne error
    ldr w11, [x10]
    cmp w11, w9
    b.ne error
    add x2, x2, #1
    b 1b
#else
    /* VblkReq with a sector, a single data sector and a status byte. */
    mov x8, #0x70000000
    add x9, x8, #64
    mov x10, #16
    stp x9, x10, [x8]
    add x11, x8, #512
    str x11, [x8, #16]
    add x12, x8, #80
    mov x10, #1
    stp x12, x10, [x8, #32]
    stp xzr, xzr, [x9]
    mov x13, #0x30000000
    mov w14, #0x37
    bl roundtrip
    mov x13, #0x30010000
    mov w14, #0x58
    bl roundtrip
    /* 256x256 BGRA8 EFI scanout. The first two pixels mark red and green.
     * The third carries the running AP counter, including after restore. */
    mov x16, #0x30200000
    mov x19, #0x71000000
    mov w20, #0xffff0000
    mov w21, #0xff00ff00
    stp w20, w21, [x19]
    dsb sy
    mov w17, #245
    str w17, [x16, #0x1034]
    mov w17, #1
    str w17, [x16, #0x1200]
    lsr x17, x19, #14
    str w17, [x16, #0x1210]
    mov w17, #0x40000
    str w17, [x16, #0x1214]
    mov w17, #32
    str w17, [x16, #0x1218]
    mov w17, #1024
    str w17, [x16, #0x1228]
    mov w17, #256
    movk w17, #256, lsl #16
    str w17, [x16, #0x121c]
    /* Map two zeroed 16 KiB pages and enable the Apple-PV root FIFO. */
    mov w17, #0xc001
    movk w17, #1, lsl #16
    str w17, [x16, #0x101c]
    add w17, w17, #1
    str w17, [x16, #0x1030]
    mov w17, #0x4000
    str w17, [x16, #0x1004]
    mov w17, #0x400
    str w17, [x16, #0x1010]
    mov w17, #1
    str w17, [x16, #0x1000]
    /* The AP consumes the edge on INTID 52 without popping the message. */
    mov x4, #0x10000000
    mov w5, #0x200
    str w5, [x4, #0xc0c]
    mov w5, #0x10
    str w5, [x3, #0x18]
2:
    ldr w6, [x4, #0x204]
    tbz w6, #20, 2b
    mov w6, #0x100000
    str w6, [x4, #0x284]
    /* APSTS_EL1 starts at 1. Tie its writable sink to the AP counter. */
    mrs x22, S3_6_C15_C12_4
    cmp x22, #1
    b.ne error
    msr S3_6_C15_C12_4, x2
    /* The M1 per-process EL0 write mask must survive CPU reset on load. */
    mov x23, #0x5a
    movk x23, #0xc3, lsl #48
    msr S3_6_C15_C3_0, x23
    /* L2, 16 KiB granule. Identity-map firmware RX and data RW. */
    mov x25, #0x72000000
    mov x26, #0x781
    str x26, [x25, #0]
    mov x26, #0x10000000
    add x26, x26, #0x405
    str x26, [x25, #64]
    mov x26, #0x30000000
    add x26, x26, #0x405
    str x26, [x25, #192]
    mov x26, #0x70000000
    add x26, x26, #0x701
    str x26, [x25, #448]
    dsb sy
    mov x26, #0x4ff
    msr mair_el1, x26
    mov x26, #0xb51c
    movk x26, #0x751c, lsl #16
    msr tcr_el1, x26
    msr ttbr0_el1, x25
    msr ttbr1_el1, x25
    /* C1_6 installs the active EL1 table. C1_7 changes the other
     * copy only. Reconstructing one from the other would lose RX. */
    mov x26, #3
    movk x26, #1, lsl #32
    msr S3_6_C15_C1_6, x26
    msr S3_6_C15_C1_7, xzr
    mov x26, #1
    msr S3_6_C15_C1_0, x26
    isb
    tlbi vmalle1
    dsb sy
    isb
    mrs x26, sctlr_el1
    orr x26, x26, #1
    msr sctlr_el1, x26
    isb
    mov x25, #0x70400000
1:
    mrs x24, S3_6_C15_C3_0
    cmp x24, x23
    b.ne error
    /* Losing the FIFO on resume leaves the guest unable to submit. */
    ldr w18, [x16, #0x1000]
    cmp w18, w17
    b.ne error
    /* Rewriting the same IRQ mask must not synthesize a second edge. */
    str w5, [x3, #0x18]
    ldr w6, [x4, #0x204]
    tbnz w6, #20, error
    ldr w6, [x3, #0x100]
    cmp w6, #0x51
    b.ne error
    ldr w10, [x11]
    cmp w10, w14
    b.ne error
    /* A missing restore leaves the later value or the power-on default. */
    mrs x22, S3_6_C15_C12_4
    cmp x22, x2
    add x2, x2, #1
    msr S3_6_C15_C12_4, x2
    b.ne error
    orr w20, w2, #0xff000000
    str w20, [x19, #8]
    /* Check RAM and re-seed after pause, when shadow grants were revoked. */
    and x26, x2, #63
    add x27, x25, x26, lsl #14
    str x2, [x27]
    ldr x28, [x27]
    cmp x2, x28
    b.ne error
    tst x2, #4095
    b.ne 1b
    tlbi vmalle1
    dsb sy
    isb
    b 1b
roundtrip:
    str w14, [x11]
    mov x10, #512
    movk x10, #1, lsl #32
    movk x10, #1, lsl #48
    str x10, [x8, #24]
    strb w14, [x12]
    str x8, [x13, #0x408]
    ldrb w15, [x12]
    cbnz w15, error
    str wzr, [x11]
    movk x10, #3, lsl #48
    str x10, [x8, #24]
    strb w14, [x12]
    str x8, [x13, #0x408]
    ldrb w15, [x12]
    cbnz w15, error
    ldr w15, [x11]
    cmp w15, w14
    b.ne error
    ret
#endif
error:
    mov x2, #0
    mov x3, #0x30250000
    wfi
    b error
