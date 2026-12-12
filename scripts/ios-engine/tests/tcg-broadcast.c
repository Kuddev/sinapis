/* SPDX-License-Identifier: MIT
 * Concurrent ARM64 TLBI. Each AP changes one shared translation and checks
 * the other AP's page after both broadcasts have completed.
 */
#include <stdint.h>

enum { page = 16384, base = 0x60000000, ram = 0x70000000, uart = 0x20000000,
       normal = (1 << 10) | (3 << 8), rounds = 4096 };
static volatile uint64_t root[2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2048] __attribute__((aligned(page)));
static volatile uint64_t pages[4][page / 8] __attribute__((aligned(page)));
static struct {
    unsigned stage;
} __attribute__((aligned(64))) sync[2];
static uint64_t remote;
static char stack[8192] __attribute__((aligned(16)));
static int started;

extern void secondary(void);
__asm__(".text\n"
        "secondary: mov sp, x0; bl run_secondary\n"
        "1: wfi; b 1b\n");

static void enable_mmu(unsigned ap)
{
    uint64_t ctl;
    /* AP1 sets TBI0: its broadcast takes the 56-bit masked range path.
     * AP0 uses the ordinary page path. Neither uses tagged data pointers. */
    uint64_t tcr = 0x751cb51cull | ((uint64_t)ap << 37);
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(tcr), "r"(root), "r"(ctl | 1) : "memory");
}

static void rendezvous(unsigned ap, unsigned step)
{
    __atomic_store_n(&sync[ap].stage, step, __ATOMIC_RELEASE);
    while (__atomic_load_n(&sync[ap ^ 1].stage, __ATOMIC_ACQUIRE) < step) {}
}

static uint64_t exchange(unsigned ap)
{
    uintptr_t va = base + ap * page;
    volatile uint64_t *peer = (volatile uint64_t *)(uintptr_t)(base + (ap ^ 1) * page);
    uint64_t errors = *peer ^ ((ap ^ 1) + 1), sum = 0;
    for (unsigned i = 0; i < rounds; i++) {
        unsigned bank = 2 * ((i + 1) & 1);
        rendezvous(ap, 2 * i + 1);
        leaf[ap] = 0;
        if ((i & 63) == 63) {
            __asm__ volatile("dsb ishst; tlbi vmalle1is; dsb ish; isb" ::: "memory");
        } else {
            __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                             :: "r"(va >> 12) : "memory");
        }
        leaf[ap] = (uintptr_t)pages[bank + ap] | normal | 3;
        __asm__ volatile("dsb ishst; isb" ::: "memory");
        rendezvous(ap, 2 * i + 2);
        uint64_t word = *peer;
        errors |= word ^ (bank + (ap ^ 1) + 1);
        sum += word;
    }
    return errors ? UINT64_MAX : sum;
}

void run_secondary(void)
{
    enable_mmu(1);
    __atomic_store_n(&remote, exchange(1), __ATOMIC_RELEASE);
}

uint64_t prepare(void)
{
    root[ram >> 25] = ram | normal | 1;
    root[uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    root[base >> 25] = (uintptr_t)leaf | 3;
    for (unsigned i = 0; i < 4; i++) {
        pages[i][0] = i + 1;
        leaf[i] = (uintptr_t)pages[i] | normal | 3;
    }
    enable_mmu(0);
    register uint64_t op __asm__("x0") = 0xc4000003; /* PSCI CPU_ON */
    register uint64_t id __asm__("x1") = 1;
    register uint64_t entry __asm__("x2") = (uintptr_t)secondary;
    register uint64_t arg __asm__("x3") = (uintptr_t)(stack + sizeof(stack));
    __asm__ volatile("dsb sy; hvc #0" : "+r"(op), "+r"(id), "+r"(entry),
                     "+r"(arg) :: "memory", "cc");
    started = !op;
    return 2 * rounds;
}

uint64_t workload(void)
{
    if (!started) {
        return 0;
    }
    uint64_t local = exchange(0), other;
    do {
        other = __atomic_load_n(&remote, __ATOMIC_ACQUIRE);
    } while (!other);
    return local == 3 * rounds && other == 2 * rounds ? local + other : 0;
}

int valid(uint64_t result)
{
    return result == 5 * rounds;
}
