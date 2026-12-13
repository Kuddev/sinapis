/* SPDX-License-Identifier: MIT
 * Freestanding vresearch101 EL1 test. Use the same VA before and after BBM,
 * then exercise unaligned, cross-page and hot reads with normal TCG pacing.
 */
#include <stdint.h>

enum { page = 16384, pages = 512, base = 0x60000000, ram = 0x70000000,
       uart = 0x20010000, normal = (1 << 10) | (3 << 8), rounds = 1024 };
enum { max_aps = 8 };
#if defined(TEST_GROUP64) || defined(TEST_FAULT)
enum { stride = 16, shift = 4 };
#else
enum { stride = 17, shift = 1 };
#endif
enum { alternate = base + 2 * pages * page };
static volatile uint64_t roots[max_aps][2048] __attribute__((aligned(page)));
static volatile uint64_t leaves[max_aps][2048] __attribute__((aligned(page)));
static volatile uint64_t data[pages][page / 8] __attribute__((aligned(4 * page)));
static struct worker {
    unsigned ap, ready, done;
    char stack[8192] __attribute__((aligned(16)));
} workers[max_aps];
static unsigned start_remap;

#ifdef TEST_RW
/* These aliases collide with the first fast-read slot. The high alias
 * also has the same low 32 address bits as the authorized window. */
static volatile uint64_t aliases[2048] __attribute__((aligned(page)));
#define HIGH_ALIAS (UINT64_C(0x100000000) + base)

static uint64_t load_word(uintptr_t va)
{
    uint64_t value;
    __asm__ volatile("ldr %0, [%1]" : "=r"(value) : "r"(va) : "memory");
    return value;
}

static unsigned request, ack, response;
static unsigned (*run_code)(void);
#ifdef TEST_INDEXED
enum { code_steps = 3 };
#else
enum { code_steps = 2 };
#endif

static unsigned execute(unsigned aps, unsigned step)
{
    if (aps == 1) {
        return run_code();
    }
    __atomic_store_n(&request, step, __ATOMIC_RELEASE);
    while (__atomic_load_n(&ack, __ATOMIC_ACQUIRE) != step) {}
    return response;
}
#endif

static uint64_t ticks(void)
{
    uint64_t t;
    __asm__ volatile("isb; mrs %0, cntvct_el0" : "=r"(t) :: "memory");
    return t;
}

static void putch(char c)
{
    volatile uint32_t *port = (volatile uint32_t *)uart;
    while (port[6] & 32) {}
    *port = c;
}

static void report(const char *name, uint64_t value)
{
    char digits[20];
    unsigned n = 0;
    while (*name) {
        putch(*name++);
    }
    do {
        digits[n++] = '0' + value % 10;
        value /= 10;
    } while (value);
    while (n) {
        putch(digits[--n]);
    }
    putch('\n');
}

static uint64_t scan(void)
{
    uint64_t sum = 0;
    for (uintptr_t i = 0; i < pages * 4; i++) {
        sum += *(volatile uint64_t *)(base + 4096 * i);
    }
    return sum;
}

#ifdef TEST_INDEXED
/* Four distant aliases borrow the same physical leaves. Interleaving
 * them prevents a new 8 MiB region from winning the selection vote. */
enum { cold_base = 0x50000000, regions = 4, span = 1 << 25 };
static int check_rewarm(void);

static int check_locality(uint64_t expected)
{
    int valid = 1;
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    for (unsigned i = 0; i < pages; i++) {
        for (unsigned j = 0; j < regions; j++) {
            uintptr_t va = cold_base + j * span + i * page;
            valid &= load_word(va) == 4 * ((i + shift) % pages) + 1;
        }
    }
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    return valid && check_rewarm() && scan() == expected && scan() == expected;
}
#endif

/* Keep the far end of the old window live while the first half of the new
 * one fills. The same slot in the two windows must produce different words. */
static int check_window(uintptr_t start, unsigned rotation)
{
    int valid = 1;
    for (unsigned i = 0; i < pages; i++) {
        unsigned slot = i == pages / 2 ? pages - 1 :
                        i == pages - 1 ? pages / 2 : i;
        uint64_t word = *(volatile uint64_t *)(start + slot * page);
        valid &= word == 4 * ((slot + rotation) % pages) + 1;
    }
    return valid;
}

enum { narrow_rounds = 4096 };

static int check_narrow(void)
{
    /* Each width must populate a different page without a preceding LDR X. */
    const uintptr_t start = base + page - 16;
    int valid = 1;
    for (unsigned r = 0; r < narrow_rounds; r++) {
        valid &= *(volatile uint8_t *)start == 0x81;
        valid &= *(volatile int8_t *)start == -127;
        valid &= *(volatile uint16_t *)(start + page) == 0x8082;
        valid &= *(volatile int16_t *)(start + page) == -32638;
        valid &= *(volatile uint32_t *)(start + 2 * page) == 0x80008083u;
        valid &= *(volatile int32_t *)(start + 2 * page) == -2147450749;
    }
    uint32_t half, word;
    __asm__ volatile("ldrh %w0, [%2]; ldur %w1, [%2, #-1]"
                     : "=&r"(half), "=r"(word)
                     : "r"((uintptr_t)base + page - 1) : "memory");
    return valid && half == 0x500 && word == 0x50000;
}

static void enable_mmu(unsigned ap)
{
    uint64_t ctl;
    volatile uint64_t *root = roots[ap], *leaf = leaves[ap];
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    root[ram >> 25] = ram | normal | 1;
    root[uart >> 25] = (uart & ~0x1ffffff) | (1 << 10) | (1 << 2) | 1;
    root[base >> 25] = (uintptr_t)leaf | 3;
#ifdef TEST_INDEXED
    if (!ap) {
        for (unsigned i = 0; i < regions; i++) {
            root[(cold_base >> 25) + i] = (uintptr_t)leaf | 3;
        }
    }
#endif
#ifdef TEST_RW
    if (!ap) {
        aliases[0] = (uintptr_t)data[77] | normal | 3;
        root[0] = (uintptr_t)aliases | 3;
        root[HIGH_ALIAS >> 25] = (uintptr_t)aliases | 3;
    }
#endif
    for (unsigned i = 0; i < pages; i++) {
        leaf[i] = (uintptr_t)data[(i + stride * ap) % pages] | normal | 3;
        leaf[2 * pages + i] = (uintptr_t)data[(i + 53) % pages] | normal | 3;
    }
    /* Just past the alias window: the low nine page bits match slot 0. */
    leaf[pages] = (uintptr_t)data[37] | normal | 3;
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0xf004ffull), "r"(0x751cb51cull), "r"(root), "r"(ctl | 1)
        : "memory");
}

extern void secondary(void);
__asm__(".text\n"
        "secondary: mov sp, x0; bl run_secondary\n"
        "1: wfi; b 1b\n");

void run_secondary(struct worker *top)
{
    struct worker *w = top - 1;
    unsigned ap = w->ap;
    enable_mmu(ap);
    int valid = *(volatile uint64_t *)base == 4 * stride * ap + 1;
    __atomic_store_n(&w->ready, 1, __ATOMIC_RELEASE);
    while (!__atomic_load_n(&start_remap, __ATOMIC_ACQUIRE)) {}
    /* Check each word: rotating a page table preserves the aggregate sum. */
    for (unsigned r = 0; r < rounds; r++) {
        for (uintptr_t i = 0; i < pages * 4; i++) {
            uint64_t v = *(volatile uint64_t *)(base + i * 4096);
            valid &= v == (i + 4 * stride * ap) % (pages * 4) + 1;
        }
    }
    __atomic_store_n(&w->done, valid ? 1 : 2, __ATOMIC_RELEASE);
#ifdef TEST_RW
    if (ap == 1) {
        for (unsigned step = 1; step <= code_steps; step++) {
            while (__atomic_load_n(&request, __ATOMIC_ACQUIRE) != step) {}
            __asm__ volatile("isb" ::: "memory");
            response = run_code();
            __atomic_store_n(&ack, step, __ATOMIC_RELEASE);
        }
    }
#endif
}

#ifdef TEST_FAULT
/* An invalid leaf inside an otherwise active window must generate an
 * architectural data abort at the original LDR, with X0 still holding VA. */
extern void read_vectors(void);
extern int expect_abort(uintptr_t va);
__asm__(".text\n"
        ".balign 2048\n"
        "read_vectors: b read_abort\n"
        ".space 508\n"
        "b read_abort\n"
        ".space 1532\n"
        "read_abort: mrs x2, elr_el1; adr x3, expect_abort; cmp x2, x3; b.ne .\n"
        "mrs x2, far_el1; cmp x2, x0; b.ne .\n"
        "mrs x2, esr_el1; ubfx x3, x2, #26, #6; cmp x3, #0x25; b.ne .\n"
        "and x2, x2, #127; cmp x2, #7; b.ne .\n"
        "adr x2, read_return; msr elr_el1, x2; mov w0, #1; eret\n"
        "expect_abort: ldr x0, [x0]; mov w0, #0\n"
        "read_return: ret\n");

/* A ring of dependent loads across 32 guest pages. Stagger offsets to
 * keep the data lines out of the same L1 set. The remapped leaf at i
 * points at physical page (i + shift) % pages. */
static uintptr_t node(unsigned i)
{
    return base + i * page + 512 + i * 64;
}

static int check_chain(void)
{
    for (unsigned i = 0; i < 32; i++) {
        data[i + shift][(512 + i * 64) / 8] = node((i + 13) % 32);
    }
    uintptr_t cursor = node(0);
    uint64_t start = ticks();
    for (unsigned r = 0; r < 131072; r++) {
        __asm__ volatile(".rept 16\n ldr %0, [%0]\n .endr"
                         : "+r"(cursor) :: "memory");
    }
    uint64_t elapsed = ticks() - start;
    report("chain=", elapsed);
    return cursor == node(0);
}

static int check_read_abort(void)
{
    /* Invalidate several populated lines before allowing a refill.
     * Include both sides of an eight-slot boundary and the last bit. */
    const unsigned holes[] = { 12, 247, 248, 511 };
    const unsigned count = sizeof(holes) / sizeof(holes[0]);
    __asm__ volatile("msr daifset, #15; msr vbar_el1, %0; isb"
                     :: "r"(read_vectors) : "memory");
    for (unsigned j = 0; j < count; j++) {
        for (unsigned i = 0; i < 4; i++) {
            uintptr_t slot = (holes[j] & ~3u) + i;
            if (*(volatile uint64_t *)(base + slot * page) != 4 * slot + 1) {
                return 0;
            }
        }
    }
    for (unsigned j = 0; j < count; j++) {
        uintptr_t va = base + holes[j] * page;
        leaves[0][holes[j]] = 0;
        __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                         :: "r"(va >> 12) : "memory");
    }
    for (unsigned j = 0; j < count; j++) {
        /* Reopen via another miss before visiting each hole. */
        for (unsigned i = 0; i < 4; i++) {
            uintptr_t other = base + (20 + i) * page;
            __asm__ volatile("tlbi vaae1is, %0; dsb ish; isb"
                             :: "r"(other >> 12) : "memory");
            if (*(volatile uint64_t *)other != 4 * (20 + i) + 1) {
                return 0;
            }
        }
        unsigned slot = holes[j];
        uintptr_t va = base + slot * page;
        if (!expect_abort(va)) {
            return 0;
        }
        leaves[0][slot] = (uintptr_t)data[slot] | normal | 3;
        __asm__ volatile("dsb ishst; isb" ::: "memory");
        if (*(volatile uint64_t *)va != 4 * slot + 1) {
            return 0;
        }
    }
    return 1;
}
#endif

#ifdef TEST_RW
/* Accept only a same-EL write permission fault at the test instruction. */
extern void vectors(void);
extern int denied(uintptr_t va, uint64_t value);
extern int denied_pair(uintptr_t va, uint64_t value);
__asm__(".text\n"
        ".balign 2048\n"
        "vectors: b abort_check\n"
        ".space 508\n"
        "b abort_check\n"
        ".space 1532\n"
        "abort_check: mrs x2, elr_el1; adr x3, denied; cmp x2, x3; b.eq 1f\n"
        "adr x3, denied_pair; cmp x2, x3; b.ne .\n"
        "1:\n"
        "mrs x2, far_el1; cmp x2, x0; b.ne .\n"
        "mrs x2, esr_el1; ubfx x3, x2, #26, #6; cmp x3, #0x25; b.ne .\n"
        "and x2, x2, #127; cmp x2, #0x4f; b.ne .\n"
        "adr x2, denied_return; msr elr_el1, x2; mov w0, #1; eret\n"
        "denied: str x1, [x0]; mov w0, #0; ret\n"
        "denied_pair: stp x1, x1, [x0]; mov w0, #0\n"
        "denied_return: ret\n");

static int pair_matches(uintptr_t va, uint64_t lo, uint64_t hi)
{
    uint64_t a, b;
    __asm__ volatile("ldp %0, %1, [%2]" : "=r"(a), "=r"(b) : "r"(va) : "memory");
    return a == lo && b == hi;
}

static void store_pair(uintptr_t va, uint64_t lo, uint64_t hi)
{
    __asm__ volatile("stp %0, %1, [%2]" :: "r"(lo), "r"(hi), "r"(va) : "memory");
}

static void remap(unsigned slot, unsigned physical, unsigned flags)
{
    uintptr_t va = base + slot * page;
    leaves[0][slot] = 0;
    __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                     :: "r"(va >> 12) : "memory");
    leaves[0][slot] = (uintptr_t)data[physical] | normal | flags | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
}

#ifdef TEST_INDEXED
/* The sampled VA may have a new leaf or no current TLB entry by the time
 * the host enables the window. Neither old write permission may survive. */
static int check_rewarm(void)
{
    enum { slot = 40, first = slot + shift, other = 79 };
    uintptr_t va = base + slot * page;
    __asm__ volatile("msr daifset, #15; msr vbar_el1, %0; isb"
                     :: "r"(vectors) : "memory");
    int valid = load_word(va) == 4 * first + 1;
    valid &= load_word(va + page) == 4 * (first + 1) + 1;
    remap(slot, other, 1 << 7);
    remap(slot + 1, other + 1, 1 << 7);
    /* Only the first VA has a current read translation before activation. */
    valid &= load_word(va) == 4 * other + 1;
    for (unsigned i = 0; i < 32; i++) {
        valid &= load_word(base + i * page) == 4 * (i + shift) + 1;
    }
    for (unsigned i = 0; i < 2; i++) {
        uintptr_t addr = va + i * page;
        valid &= denied(addr, 0xabcdef) && load_word(addr) == 4 * (other + i) + 1;
        valid &= data[first + i][0] == 4 * (first + i) + 1;
        remap(slot + i, first + i, 0);
    }
    return valid;
}

/* Prime both ends of all eight write-tracking words. Downgrade each
 * leaf before its next store, including the last index of the window. */
static int check_write_tags(void)
{
    enum { count = 16, offset = 6144 };
    int valid = 1;
    for (unsigned i = 0; i < count; i++) {
        unsigned slot = (i / 2) * 64 + (i & 1) * 63;
        uintptr_t va = base + slot * page + offset;
        remap(slot, slot, 0);
        valid &= load_word(va) == 0;
    }
    for (unsigned i = 0; i < count; i++) {
        unsigned slot = (i / 2) * 64 + (i & 1) * 63;
        unsigned target = (slot + 97) % pages;
        uintptr_t va = base + slot * page + offset;
        remap(slot, target, 1 << 7);
        valid &= denied(va, 0xbbcc) && load_word(va) == 0;
        valid &= data[slot][offset / 8] == 0 && data[target][offset / 8] == 0;
    }
    return valid;
}
#endif

static int check_group(void)
{
    enum { slot = 320, target = 384, off = 2048 };
    uintptr_t va = base + (slot + 1) * page + off;
    volatile uint64_t *word = (volatile uint64_t *)va;
    volatile uint64_t *alias = &data[target + 1][off / 8];
    int valid = 1;
    /* Populate in reverse order. The fourth fill authorizes all leaves. */
    for (int i = 3; i >= 0; i--) {
        remap(slot + i, target + i, 0);
        valid &= *(volatile uint64_t *)(va + (i - 1) * (intptr_t)page) == 0;
    }
    for (unsigned i = 1; i <= 4096; i++) {
        *word = i;
        valid &= *alias == i;
    }
    /* A sibling downgrade retires all four grants for grouped views.
     * With independent views this leaf must keep its own grant. */
    remap(slot + 2, target + 2, 1 << 7);
    valid &= *(volatile uint64_t *)(va + page) == 0;
    valid &= denied(va + page, 0x1234) && !data[target + 2][off / 8];
    for (unsigned i = 1; i <= 512; i++) {
        *word = i;
        valid &= *alias == i;
    }
    remap(slot + 2, target + 2, 0);
    valid &= *(volatile uint64_t *)(va + page) == 0;
    *word = 0x12345678;
#ifndef TEST_INDEXED
    /* Reuse the same section offset. Each host view must cover exactly
     * one or four independently checked translations on each transition. */
    for (unsigned round = 0; round < 4; round++) {
        unsigned ro = !(round & 1);
        for (unsigned i = 0; i < 4; i++) {
            remap(slot + i, target + i, ro << 7);
            valid &= load_word(base + (slot + i) * page + off) ==
                     data[target + i][off / 8];
        }
        if (ro) {
            for (unsigned i = 0; i < 4; i++) {
                valid &= denied(base + (slot + i) * page + off, 0x421);
            }
        } else {
            *word = 0x12345678 + round;
            valid &= *alias == 0x12345678 + round;
        }
    }
    return valid && *alias == 0x1234567b;
#else
    return valid && *alias == 0x12345678;
#endif
}

static int check_stores(unsigned aps)
{
    enum { slot = 96, original = slot + shift, moved = original + 1, off = 1024 };
    uintptr_t va = base + slot * page + off;
    volatile uint64_t *word = (volatile uint64_t *)va;
    volatile uint64_t *a = &data[original][off / 8], *b = &data[moved][off / 8];
    __asm__ volatile("msr daifset, #15; msr vbar_el1, %0; isb"
                     :: "r"(vectors) : "memory");
#ifdef TEST_FAULT
    /* The chain workload can evict a sibling from the direct TLB.
     * Refill the other three leaves before requesting a grouped grant. */
    for (unsigned i = 1; i < 4; i++) {
        remap(slot + i, original + i, 0);
        if (load_word(va + i * page) != 0) {
            return 0;
        }
    }
#endif
    remap(slot, original, 0);
    /* After TLBI only a 128-bit load can grant this page to the loop. */
    int valid = pair_matches(va, 0, 0);
    for (uint64_t i = 1; i <= 4096; i++) {
        store_pair(va + 16, i, ~i);
        valid &= a[2] == i && a[3] == ~i && pair_matches(va + 16, i, ~i);
        __asm__ volatile("str %0, [%1]; strb %w0, [%1, #1]; "
                         "strh %w0, [%1, #2]; str %w0, [%1, #4]"
                         :: "r"(i), "r"(va) : "memory");
        valid &= *a == ((i & 255) * 257 + (i << 16) + (i << 32));
    }
    uint64_t last = *a;
    uintptr_t edge = base + (slot + 1) * page - 4;
    uint64_t cross = UINT64_C(0xd17af007ae3265bc);
    __asm__ volatile("str %0, [%1]" :: "r"(cross), "r"(edge) : "memory");
    valid &= data[original][page / 8 - 1] == (cross << 32);
    valid &= data[moved][0] == (cross >> 32);
    /* Neither an in-page misalignment nor a split pair can take the grant. */
    store_pair(va + 40, cross, ~cross);
    valid &= a[5] == cross && a[6] == ~cross && pair_matches(va + 40, cross, ~cross);
    store_pair(edge - 4, ~cross, cross);
    valid &= data[original][page / 8 - 1] == ~cross && data[moved][0] == cross;
    valid &= pair_matches(edge - 4, ~cross, cross);
    remap(slot, original, 1 << 7);
    valid &= *word == last;
    valid &= denied(va, 0xdeadbeef) && *a == last;
    valid &= denied_pair(va + 16, cross) && a[2] == 4096 && a[3] == ~UINT64_C(4096);
    /* Device and tagged-normal PTEs can refer to the same RAM. Neither
     * may install a fast write grant after a successful aligned load. */
    for (unsigned attr = 1; attr <= 2; attr++) {
        remap(slot, original, attr << 2);
        valid &= pair_matches(va, last, 0);
        store_pair(va + 16, cross, attr);
        valid &= a[2] == cross && a[3] == attr;
    }
    /* Relocate a run, including the downgraded page at its end. */
    for (unsigned i = 3; i > 0; i--) {
        remap(slot - i, moved - i, 0);
        valid &= *(volatile uint64_t *)(va - page * i) == data[moved - i][off / 8];
    }
    remap(slot, moved, 0);
    valid &= *word == 0;
    *word = 0x1234;
    valid &= *b == 0x1234 && *a == last;

    /* Translate code through the identity alias. Protecting that physical
     * page must also retire the window's fast store before patching it. */
    run_code = (void *)b;
    *word = UINT64_C(0xd65f03c052800020); /* mov w0, #1; ret */
    volatile uint64_t *patch = word;
#ifdef TEST_INDEXED
    /* Prime another writable alias and an independent page. No TLBI
     * between fetching the code and checking the surviving grant. */
    enum { neighbor = 344, alias = 345, offset = 3072 };
    uintptr_t other = base + neighbor * page + offset;
    remap(neighbor, neighbor, 0);
    remap(alias, moved, 0);
    patch = (volatile uint64_t *)(uintptr_t)(base + alias * page + off);
    valid &= load_word(other) == 0;
    valid &= load_word((uintptr_t)patch) == UINT64_C(0xd65f03c052800020);
#endif
    __asm__ volatile("dsb ish; isb" ::: "memory");
    valid &= execute(aps, 1) == 1;
#ifdef TEST_INDEXED
    *(volatile uint64_t *)other = 0x5566;
    valid &= data[neighbor][offset / 8] == 0x5566;
#endif
    *patch = UINT64_C(0xd65f03c052800040); /* mov w0, #2; ret */
    __asm__ volatile("dsb ish; isb" ::: "memory");
    valid &= execute(aps, 2) == 2;
#ifdef TEST_INDEXED
    *word = UINT64_C(0xd65f03c052800060); /* mov w0, #3; ret */
    __asm__ volatile("dsb ish; isb" ::: "memory");
    valid &= execute(aps, code_steps) == 3;
#endif

    /* Force a transition from a linear run to private, scattered views.
     * Re-read each VA to exercise both the fill and the inline load. */
    for (unsigned i = 0; i < 128; i++) {
        unsigned physical = 256 + ((37 * i + 7) % 128);
        remap(128 + i, physical, 0);
        volatile uint64_t *p = (volatile uint64_t *)(uintptr_t)
                               (base + (128 + i) * page);
        valid &= *p == 4 * physical + 1;
        valid &= *p == 4 * physical + 1;
    }
    /* Populate an aligned group using only stores. The final leaf must
     * fill even on a host that can only alias all four leaves together. */
    enum { cold = 448, dest = 456, count = 4096 };
    uintptr_t cold_va = base + cold * page + 2048;
    volatile uint64_t *cold_word = (volatile uint64_t *)cold_va;
    for (unsigned i = 0; i < 4; i++) {
        remap(cold + i, dest + i, 0);
    }
    for (unsigned i = 3; i > 0; i--) {
        *(volatile uint64_t *)(cold_va + i * page) = 0x1100 + i;
        valid &= data[dest + i][256] == 0x1100 + i;
    }
    *cold_word = 0x1155;
    valid &= data[dest][256] == 0x1155;
    for (unsigned i = 1; i <= count; i++) {
        *cold_word = i;
        valid &= data[dest][256] == i;
    }
    remap(cold, dest, 1 << 7);
    valid &= denied(cold_va, 0x3344) && data[dest][256] == count;
#ifdef TEST_INDEXED
    /* Revisit the whole permutation without loading through the window
     * first. Each store must reach its own physical leaf. */
    for (unsigned j = 0; j < 128; j++) {
        unsigned i = (61 * j + 3) % 128;
        unsigned physical = 256 + ((37 * i + 7) % 128);
        volatile uint64_t *p = (volatile uint64_t *)(uintptr_t)
                               (base + (128 + i) * page);
        p[1] = 0x10000 + j;
        valid &= data[physical][1] == 0x10000 + j;
        valid &= p[1] == 0x10000 + j;
    }
    /* Same low address bits as slot zero, different physical page. */
    remap(0, 42, 0);
    valid &= load_word(base) == 4 * 42 + 1;
    *(volatile uint64_t *)(HIGH_ALIAS + 8) = 0x1234;
    valid &= data[77][1] == 0x1234 && data[42][1] == 0;
    valid &= load_word(base + 8) == 0;
#endif
    /* Exercise an aligned run after adaptive has left direct RAM. */
    return valid && check_group();
}
#endif

void test_main(void)
{
    uint64_t hz;
    volatile uint64_t *leaf = leaves[0];
    __asm__ volatile("mrs %0, cntfrq_el0" : "=r"(hz));
    for (unsigned i = 0; i < pages; i++) {
        data[i][page / 8 - 2] = 0x80008081u + i;
        for (unsigned j = 0; j < 4; j++) {
            data[i][j * 512] = 4 * i + j + 1;
        }
    }
    enable_mmu(0);
#ifdef TEST_RW
    /* A fresh MMU descriptor must not interpret zero as a grant. */
    int aliases_ok = load_word(0) == 4 * 77 + 1;
#ifdef TEST_INDEXED
    __asm__ volatile("str %0, [%1]" :: "r"(0xddaaull), "r"(0ull) : "memory");
    aliases_ok &= data[77][0] == 0xddaa;
    data[77][0] = 4 * 77 + 1;
#endif
#endif
    unsigned aps;
    for (aps = 1; aps < max_aps; aps++) {
        workers[aps].ap = aps;
        register uint64_t op __asm__("x0") = 0xc4000003; /* PSCI CPU_ON */
        register uint64_t id __asm__("x1") = aps;
        register uint64_t entry __asm__("x2") = (uintptr_t)secondary;
        register uint64_t arg __asm__("x3") = (uintptr_t)(&workers[aps] + 1);
        __asm__ volatile("dsb sy; hvc #0" : "+r"(op), "+r"(id), "+r"(entry),
                         "+r"(arg) :: "memory", "cc");
        if (op) {
            break;
        }
        while (!__atomic_load_n(&workers[aps].ready, __ATOMIC_ACQUIRE)) {}
    }
    const uint64_t expected = (pages * 4ull) * (pages * 4 + 1) / 2;
    int valid = check_narrow();
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    uint64_t start = ticks(), initial = scan(), cold = ticks() - start;
    valid &= initial == expected;
#ifdef TEST_FAULT
    valid &= check_read_abort();
    report("read_abort=", valid);
#endif
#ifdef TEST_RW
    aliases_ok &= load_word(base) == 1 && load_word(HIGH_ALIAS) == 4 * 77 + 1;
    aliases_ok &= load_word(base) == 1 && load_word(0) == 4 * 77 + 1;
    valid &= aliases_ok;
#endif
    valid &= *(volatile uint64_t *)(uintptr_t)(base + pages * page) == 149;
    valid &= check_window(alternate, 53);
    valid &= check_window(base, 0);
    /* A global invalidation must retire every derived read translation. */
    __asm__ volatile("dsb ishst; tlbi vmalle1; dsb ish; isb" ::: "memory");
    valid &= scan() == expected;
    __atomic_store_n(&start_remap, 1, __ATOMIC_RELEASE);
    start = ticks();
    for (unsigned i = 0; i < pages; i++) {
        uintptr_t va = base + i * page;
        unsigned other = (i + shift) % pages;
        leaf[i] = 0;
        __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                         :: "r"(va >> 12) : "memory");
        leaf[i] = (uintptr_t)data[other] | normal | 3;
        __asm__ volatile("dsb ishst; isb" ::: "memory");
        valid &= *(volatile uint64_t *)va == 4 * other + 1;
    }
    uint64_t remap = ticks() - start;
    uint64_t cross;
    __asm__ volatile("ldr %0, [%1]" : "=r"(cross) :
                     "r"((uintptr_t)base + page - 4) : "memory");
    valid &= cross == ((4ull * (shift + 1) + 1) << 32);
    valid &= *(volatile uint64_t *)(uintptr_t)(base + pages * page) == 149;
    uint64_t sum = 0;
    start = ticks();
    for (unsigned r = 0; r < rounds; r++) {
        sum += scan();
    }
    uint64_t hot = ticks() - start;
#ifdef TEST_FAULT
    valid &= check_chain();
#endif
    for (unsigned ap = 1; ap < aps; ap++) {
        unsigned done;
        do {
            done = __atomic_load_n(&workers[ap].done, __ATOMIC_ACQUIRE);
        } while (!done);
        valid &= done == 1;
    }
#ifdef TEST_RW
#ifdef TEST_INDEXED
    valid &= check_locality(expected);
    report("cold_aliases=", pages * regions);
    report("cold_remaps=", 2);
#endif
    int stores = check_stores(aps);
#ifdef TEST_GROUP64
    report("group64=", 1);
#endif
    report("stores=", stores);
    report("after_scatter=", 1);
#ifdef TEST_INDEXED
    valid &= check_write_tags();
    report("code_aliases=", 2);
    report("tag_downgrades=", 16);
    report("indexed_stores=", 128);
#else
    report("view_changes=", 4);
#endif
    report("cold_stores=", 4096);
    report("pair_stores=", 4096);
    valid &= stores;
#endif
    report("aps=", aps);
    report("narrow=", 6 * narrow_rounds);
    report("hz=", hz);
    report("cold=", cold);
    report("remap=", remap);
    report("hot=", hot);
    report("checksum=", sum);
    report("valid=", valid && sum == expected * rounds);
}
