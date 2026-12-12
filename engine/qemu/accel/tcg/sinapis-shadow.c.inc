/* SPDX-License-Identifier: GPL-2.0-or-later */
/* Included by cputlb.c after MMULookupLocals. AP0 only, VM lifetime RAM.
 * SoftMMU authorizes each alias. The optional JIT path borrows each read
 * translation until its owning TLB entry changes or the view is revoked.
 * Translated code never embeds a host address.
 */
#include "qemu/cutils.h"
#include "qemu/sinapis-shadow.h"
#include "system/runstate.h"
#ifdef CONFIG_WIN32
#include "qemu/sinapis-shared-memory.h"
#endif

typedef struct SinapisProbe {
    SinapisShadow window;
    MemoryRegion *ram;
    intptr_t file;
    uint64_t base, file_start;
    uint64_t offsets[SINAPIS_SHADOW_SLOTS];
    uint64_t candidates, mapped, replaced, reads, failed;
    bool active, observe, verify, fast;
} SinapisProbe;

static SinapisProbe sinapis_probe;

QEMU_BUILD_BUG_ON(SINAPIS_SHADOW_SLOTS != 512 || SINAPIS_SHADOW_PAGE != 16384);

static void sinapis_drop_aliases(CPUState *cpu)
{
    for (int i = 0; i < NB_MMU_MODES; i++) {
        sinapis_shadow_invalidate(cpu_tlb_fast(cpu, i));
    }
}

/* VM change callbacks run before resume and after pausing all vCPUs. */
static void sinapis_shadow_vm_changed(void *opaque, bool running, RunState state)
{
    SinapisProbe *p = opaque;
    if (running == p->active) {
        return;
    }
    if (running) {
        if (!p->observe && !sinapis_shadow_init(&p->window)) {
            warn_report("shadow: host alias window unavailable; using SoftMMU");
            return;
        }
        memset(p->offsets, 0xff, sizeof(p->offsets));
        p->mapped = p->replaced = p->candidates = p->reads = p->failed = 0;
        p->active = true;
        return;
    }
    p->active = false;
    if (p->fast) {
        CPUState *cpu;
        uint64_t checks = 0, hits = 0;
        CPU_FOREACH(cpu) {
            sinapis_drop_aliases(cpu);
            for (int i = 0; i < NB_MMU_MODES; i++) {
                CPUTLBDescFast *f = cpu_tlb_fast(cpu, i);
                checks += f->shadow_checks;
                hits += f->shadow_hits;
                f->shadow_checks = f->shadow_hits = 0;
            }
        }
        info_report("shadow: checks=%" PRIu64 " hits=%" PRIu64, checks, hits);
    }
    info_report("shadow: candidates=%" PRIu64 " mapped=%" PRIu64
                " replaced=%" PRIu64 " reads=%" PRIu64 " faults=%" PRIu64
                " failed=%" PRIu64, p->candidates, p->mapped, p->replaced,
                p->reads, p->window.faults, p->failed);
    if (!p->observe) {
        sinapis_shadow_destroy(&p->window);
    }
}

void sinapis_tcg_shadow_register(MemoryRegion *ram)
{
    SinapisProbe *p = &sinapis_probe;
    const char *mode = g_getenv("SINAPIS_TCG_SHADOW");
    const char *addr = g_getenv("SINAPIS_TCG_SHADOW_BASE");
    RAMBlock *rb = ram->ram_block;

    if (!mode) {
        return;
    }
    p->fast = !strcmp(mode, "fastread") || !strcmp(mode, "fastverify");
    p->observe = !strcmp(mode, "observe");
    p->verify = !strcmp(mode, "verify");
    if (!p->fast && !p->observe && !p->verify && strcmp(mode, "read")) {
        return;
    }
    if (!addr || qemu_strtou64(addr, NULL, 0, &p->base) ||
        p->base % SINAPIS_SHADOW_PAGE || p->base >= (1ULL << 48) ||
        TARGET_PAGE_BITS != 14 || !rb || !memory_region_is_ram(ram) ||
        memory_region_is_ram_device(ram) || memory_region_has_guest_memfd(ram) ||
        qemu_ram_get_used_length(rb) != qemu_ram_get_max_length(rb)) {
        warn_report("shadow: require a 16 KiB aligned base and fixed AP RAM");
        return;
    }
    if (!p->observe) {
#ifdef CONFIG_WIN32
        p->file = (intptr_t)sinapis_memory_section(ram);
        if (!p->file || ram->align != SINAPIS_SHADOW_GUARD) {
            warn_report("shadow: require a regular Sinapis RAM section");
            return;
        }
#else
        int fd = qemu_ram_get_fd(rb);
        int seals = fd < 0 ? -1 : fcntl(fd, F_GET_SEALS);
        if (!qemu_ram_is_shared(rb) || seals < 0 || !(seals & F_SEAL_SHRINK)) {
            warn_report("shadow: require shared memfd sealed against shrinking");
            return;
        }
        p->file = fd;
        p->file_start = qemu_ram_get_fd_offset(rb);
#endif
    }
    p->ram = ram;
    qemu_add_vm_change_state_handler(sinapis_shadow_vm_changed, p);
}

static bool sinapis_probe_ld8(CPUState *cpu, MMULookupLocals *l, uint64_t *out)
{
    SinapisProbe *p = &sinapis_probe;
    MMULookupPageData *page = &l->page[0];
    uint64_t delta = page->addr - p->base;
    unsigned slot = delta / SINAPIS_SHADOW_PAGE;
    unsigned within = delta % SINAPIS_SHADOW_PAGE;

    if (cpu->cpu_index != 0 || current_cpu != cpu || !qemu_cpu_is_self(cpu) ||
        !p->active ||
        delta > SINAPIS_SHADOW_SIZE - 8 || (within & 7) || page->flags ||
        (l->memop & (MO_BSWAP | MO_SIZE)) != MO_LEUQ ||
        page->full->lg_page_size < 14 || page->full->tlb_fill_flags ||
        page->full->section->mr != p->ram || page->full->section->readonly ||
        cpu->singlestep_enabled || !QTAILQ_EMPTY(&cpu->watchpoints) ||
        /* TCG always tracks code writes. No store uses this window. */
        (memory_region_get_dirty_log_mask(p->ram) & DIRTY_CLIENTS_NOCODE)) {
        return false;
    }
    p->candidates++;
    if (p->observe || p->failed) {
        return false;
    }
    RAMBlock *rb = p->ram->ram_block;
    uint64_t length = qemu_ram_get_used_length(rb);
    uint64_t offset = (uintptr_t)page->haddr -
                      (uintptr_t)qemu_ram_get_host_addr(rb) - within;
    if (length < SINAPIS_SHADOW_PAGE || offset > length - SINAPIS_SHADOW_PAGE ||
        offset % SINAPIS_SHADOW_PAGE || offset > UINT64_MAX - p->file_start) {
        return false;
    }
    if (p->offsets[slot] != offset) {
        bool replace = p->offsets[slot] != UINT64_MAX;
        if (replace && p->fast) {
            /* AP0 is the sole mapping writer. All modes share the VA slot. */
            for (int i = 0; i < NB_MMU_MODES; i++) {
                sinapis_shadow_forget(cpu_tlb_fast(cpu, i), page->addr);
            }
        }
        if (replace && p->verify) {
            /* Only the fault-injection run touches a revoked placeholder. */
            uint64_t ignored;
            uint64_t before = p->window.faults;
            if (!sinapis_shadow_unmap(&p->window, slot) ||
                sinapis_shadow_read(&p->window, slot, within, &ignored) ||
                p->window.faults != before + 1) {
                p->failed++;
                return false;
            }
        }
        if (!sinapis_shadow_map(&p->window, slot, p->file, p->file_start + offset)) {
            if (p->fast) {
                sinapis_drop_aliases(cpu);
            }
            p->failed++;
            return false;
        }
        p->offsets[slot] = offset;
        p->mapped++;
        if (replace) {
            p->replaced++;
            if (p->verify) {
                return false;
            }
        }
    }
    if (!sinapis_shadow_read(&p->window, slot, within, out)) {
        if (p->fast) {
            sinapis_drop_aliases(cpu);
        }
        p->failed++;
        return false;
    }
    if (p->fast) {
        CPUTLBEntry *entry = tlb_entry(cpu, l->mmu_idx, page->addr);
        uintptr_t tag = page->addr - within;
        /* Never promote a helper-only lookup (MMIO, flags, subpage, etc.).
         * The current direct-mapped entry must authorize this exact read. */
        if (entry->addr_read == tag &&
            entry->addend + page->addr == (uintptr_t)page->haddr) {
            CPUTLBDescFast *f = cpu_tlb_fast(cpu, l->mmu_idx);
            f->shadow_base = p->base;
            f->shadow_addend = (uintptr_t)p->window.base - p->base;
            f->shadow_valid[slot / 64] |= UINT64_C(1) << (slot & 63);
        }
    }
    p->reads++;
    return true;
}
