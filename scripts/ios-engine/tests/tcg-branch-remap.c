/* SPDX-License-Identifier: MIT
 * Two APs share a call site but use different mappings of the
 * same code VA. Each remaps its page and rewrites a live function via an
 * alias. They must never use each other's TB or an obsolete translation.
 */
#include <stdint.h>

enum { page = 16384, base = 0x60000000, ram = 0x70000000, uart = 0x20000000,
       phys = 0x72000000, normal = (1 << 10) | (3 << 8), targets = 16 };
#ifdef TCG_REMAP_STRESS
/* Force repeated descriptor reuse with a 1 MiB translation cache. */
enum { rounds = 2048, sweeps = 16 };
#elif defined(TCG_DIRECT_REMAP)
/* Exercise all 16 rewritten targets and leave each mapping hot long
 * enough to distinguish repeated direct exits from the cost of TLBI. */
enum { rounds = 32, sweeps = 1024 };
#else
enum { rounds = 128, sweeps = 16 };
#endif
static volatile uint64_t root[2][2048] __attribute__((aligned(page)));
static volatile uint64_t leaf[2][2048] __attribute__((aligned(page)));
static unsigned stage[2];
static int started;
static uint64_t remote;
static char stack[8192] __attribute__((aligned(16)));

extern void secondary(void);
__asm__(".text\n"
        "secondary: mov sp, x0; bl run_secondary\n"
        "1: wfi; b 1b\n");

#ifdef TCG_RETURN_REMAP
/* The callee lives outside both banks. On request, switch the page
 * containing the saved LR while the caller is suspended. */
extern void change_caller(void);
__asm__(".text\n"
        "change_caller: cbz x2, 1f\n"
        "str xzr, [x0]; dsb ishst; tlbi vaae1is, x3; dsb ish; isb\n"
        "str x2, [x0]; dsb ishst; isb\n"
        "1: ret\n");

static uint64_t call_bank(uintptr_t pc, unsigned ap, uint64_t pte)
{
    uint64_t (*fn)(volatile uint64_t *, void (*)(void), uint64_t, uint64_t) =
        (void *)pc;
    return fn(&leaf[ap][0], change_caller, pte, base >> 12);
}
#endif

static unsigned target_offset(unsigned index)
{
#ifdef TCG_BRANCH_COLLIDE
    /* Two distinct 16-byte functions in each instruction-hash slot. */
    return ((index & 7) * 16) ^ ((index & 8) ? 0x1110 : 0);
#else
    return index * 1024;
#endif
}

static void emit(unsigned bank, unsigned index, unsigned value)
{
    uintptr_t pa = phys + bank * page + target_offset(index);
#ifdef TCG_RETURN_REMAP
    /* mov x17, x30; blr x1; movz x0, #value; ret x17 */
    *(volatile uint64_t *)pa = UINT64_C(0xd63f0020aa1e03f1);
    *(volatile uint64_t *)(pa + 8) = UINT64_C(0xd65f0220d2800000) | (value << 5);
#else
    /* movz x0, #value; ret */
    *(volatile uint64_t *)pa = UINT64_C(0xd65f03c0d2800000) | (value << 5);
#endif
    __asm__ volatile("dc cvau, %0; dsb ish" :: "r"(pa) : "memory");
}

static void map_bank(unsigned ap, unsigned bank)
{
    leaf[ap][0] = 0;
    __asm__ volatile("dsb ishst; tlbi vaae1is, %0; dsb ish; isb"
                     :: "r"((uintptr_t)base >> 12) : "memory");
    leaf[ap][0] = (phys + bank * page) | normal | (1 << 11) | 3;
    __asm__ volatile("dsb ishst; isb" ::: "memory");
}

static void enable_mmu(unsigned ap)
{
    uint64_t ctl;
    uint64_t ttbr = (uintptr_t)root[ap] | ((uint64_t)(ap + 1) << 56);
    root[ap][ram >> 25] = ram | normal | 1;
    root[ap][phys >> 25] = phys | normal | 1;
    root[ap][uart >> 25] = uart | (1 << 10) | (1 << 2) | 1;
    root[ap][base >> 25] = (uintptr_t)leaf[ap] | 3;
#ifdef TCG_DIRECT_REMAP
    /* One shared page of branch stubs. Each jumps to a different offset
     * of the preceding page, whose physical mapping differs on each AP. */
    leaf[ap][1] = (phys + 4 * page) | normal | 3;
#endif
    __asm__ volatile("mrs %0, sctlr_el1" : "=r"(ctl));
    __asm__ volatile(
        "dsb sy; msr mair_el1, %0; msr tcr_el1, %1\n"
        "msr ttbr0_el1, %2; msr ttbr1_el1, %2; isb\n"
        "tlbi vmalle1; dsb sy; isb; msr sctlr_el1, %3; isb"
        :: "r"(0x4ffull), "r"(0x751cb51cull), "r"(ttbr), "r"(ctl | 1)
        : "memory");
}

uint64_t prepare(void)
{
    enable_mmu(0);
#ifdef TCG_DIRECT_REMAP
    for (unsigned i = 0; i < targets; i++) {
        uintptr_t stub = phys + 4 * page + target_offset(i);
#ifdef TCG_REMAP_STRESS
        /* Exercise both exits of CBZ and a BL with a live return prediction.
         * The two paths call distinct functions on the remapped page. */
        volatile uint32_t *code = (volatile uint32_t *)stub;
        uint32_t delta = target_offset((i + 1) % targets) - target_offset(i) - page;
        code[0] = 0xb4000000 | (((delta >> 2) & 0x7ffff) << 5); /* cbz x0, next */
        code[1] = 0xaa1e03f1;                                  /* mov x17, x30 */
        code[2] = 0x94000000 | ((-(page / 4 + 2)) & 0x03ffffff); /* bl current */
        code[3] = 0xd65f0220;                                  /* ret x17 */
#else
        *(volatile uint32_t *)stub = 0x14000000 | ((-(page / 4)) & 0x03ffffff);
#endif
        __asm__ volatile("dc cvau, %0; dsb ish" :: "r"(stub) : "memory");
    }
#endif
    for (unsigned bank = 0; bank < 4; bank++) {
        for (unsigned i = 0; i < targets; i++) {
            emit(bank, i, 1 + bank * targets + i);
        }
    }
    __asm__ volatile("ic iallu; dsb ish; isb" ::: "memory");
    register uint64_t op __asm__("x0") = 0xc4000003;
    register uint64_t id __asm__("x1") = 1;
    register uint64_t entry __asm__("x2") = (uintptr_t)secondary;
    register uint64_t arg __asm__("x3") = (uintptr_t)(stack + sizeof(stack));
    __asm__ volatile("dsb sy; hvc #0" : "+r"(op), "+r"(id), "+r"(entry),
                     "+r"(arg) :: "memory", "cc");
    started = !op;
#ifdef TCG_RETURN_REMAP
    return 2 * rounds * (sweeps * targets + 2);
#else
    return 2 * rounds * sweeps * targets;
#endif
}

static __attribute__((noinline)) uint64_t dispatch(unsigned ap)
{
    uint64_t sum = 0, errors = 0;
    for (unsigned r = 0; r < rounds; r++) {
        unsigned bank = 2 * ap + (r & 1), changed = (r / 2) % targets;
        unsigned replacement = 1000 + r + ap * rounds;
        map_bank(ap, bank);
        __atomic_store_n(&stage[ap], r + 1, __ATOMIC_RELEASE);
        while (__atomic_load_n(&stage[ap ^ 1], __ATOMIC_ACQUIRE) <= r) {}
        for (unsigned s = 0; s < sweeps; s++) {
            if (s == sweeps / 2) {
#ifdef TCG_RETURN_REMAP
                /* Return into the alternate bank and back before
                 * modifying the caller's code. */
                unsigned other = bank ^ 1;
                uintptr_t pc = base + target_offset(changed);
                uint64_t flags = normal | (1 << 11) | 3;
                uint64_t v = call_bank(pc, ap, (phys + other * page) | flags);
                errors |= v ^ (1 + other * targets + changed);
                v = call_bank(pc, ap, (phys + bank * page) | flags);
                errors |= v ^ (1 + bank * targets + changed);
#endif
                emit(bank, changed, replacement);
                __asm__ volatile("ic ivau, %0; dsb ish; isb"
                                 :: "r"((uintptr_t)base + target_offset(changed)) : "memory");
            }
            for (unsigned i = 0; i < targets; i++) {
                unsigned target = i;
                uintptr_t pc = base + target_offset(i);
#ifdef TCG_DIRECT_REMAP
                pc += page;
#endif
#ifdef TCG_RETURN_REMAP
                uint64_t v = call_bank(pc, ap, 0);
#elif defined(TCG_DIRECT_REMAP) && defined(TCG_REMAP_STRESS)
                uint64_t (*fn)(uint64_t) = (void *)pc;
                uint64_t v = fn(s & 1);
                target = (s & 1) ? i : (i + 1) % targets;
#else
                uint64_t (*fn)(void) = (void *)pc;
                uint64_t v = fn();
#endif
                unsigned want = s >= sweeps / 2 && target == changed ?
                                replacement : 1 + bank * targets + target;
                errors |= v ^ want;
                sum += v;
            }
        }
        emit(bank, changed, 1 + bank * targets + changed);
        __asm__ volatile("ic ivau, %0; dsb ish; isb"
                         :: "r"((uintptr_t)base + target_offset(changed)) : "memory");
    }
    return errors ? UINT64_MAX : sum;
}

void run_secondary(void)
{
    enable_mmu(1);
    __atomic_store_n(&remote, dispatch(1), __ATOMIC_RELEASE);
}

uint64_t workload(void)
{
    if (!started) {
        return 0;
    }
    uint64_t local = dispatch(0), other;
    do {
        other = __atomic_load_n(&remote, __ATOMIC_ACQUIRE);
    } while (!other);
    return local == UINT64_MAX || other == UINT64_MAX ? 0 : local + other;
}

static uint64_t expected(unsigned ap)
{
    uint64_t sum = 0;
    for (unsigned r = 0; r < rounds; r++) {
        unsigned first = 1 + (2 * ap + (r & 1)) * targets;
        sum += sweeps * targets * (2 * first + targets - 1) / 2;
        sum += sweeps / 2 * (1000 + r + ap * rounds - first - (r / 2) % targets);
    }
    return sum;
}

int valid(uint64_t result)
{
    return result == expected(0) + expected(1);
}
