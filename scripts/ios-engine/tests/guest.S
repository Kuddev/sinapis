.section .text.boot
.global _start
_start:
    ldr x0, =stack_top
    mov sp, x0
    bl test_main
1:  wfi
    b 1b
.section .bss
.balign 16
stack:
    .skip 32768
stack_top:
