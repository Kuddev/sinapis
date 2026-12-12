/* SPDX-License-Identifier: GPL-2.0-or-later */
/* Included by cputlb.c after MMULookupLocals. APs only, VM lifetime RAM.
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
    uint64_t offsets[SINAPIS_SHADOW_SLOTS];
    uint64_t candidates, mapped, replaced, reads, failed;
    bool ready;
} SinapisProbe;

typedef struct SinapisShadowConfig {
    MemoryRegion *ram;
    intptr_t file;
    uint64_t base, file_start;
    unsigned ap_count;
    bool observe, verify, fast;
    SinapisProbe *probes;
} SinapisShadowConfig;

static SinapisShadowConfig sinapis_shadow;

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
    SinapisShadowConfig *cfg = opaque;
    CPUState *cpu;

    if (running == (cfg->probes != NULL)) {
        return;
    }
    if (running) {
#ifdef CONFIG_WIN32
        if (!cfg->observe) {
            HANDLE proc = GetCurrentProcess(), section;
            HANDLE src = (HANDLE)sinapis_memory_section(cfg->ram);
            if (!src || !DuplicateHandle(proc, src, proc, &section,
                                         SECTION_MAP_READ, FALSE, 0)) {
                warn_report("shadow: cannot duplicate RAM section");
                return;
            }
            cfg->file = (intptr_t)section;
        }
#endif
        memory_region_ref(cfg->ram);
        cfg->probes = g_new0(SinapisProbe, cfg->ap_count);
        return;
    }

    CPU_FOREACH(cpu) {
        unsigned ap = cpu->cpu_index;
        if (ap >= cfg->ap_count) {
            continue;
        }
        SinapisProbe *p = &cfg->probes[ap];
        uint64_t checks = 0, hits = 0;
        if (cfg->fast) {
            sinapis_drop_aliases(cpu);
            for (int i = 0; i < NB_MMU_MODES; i++) {
                CPUTLBDescFast *f = cpu_tlb_fast(cpu, i);
                checks += f->shadow_checks;
                hits += f->shadow_hits;
                f->shadow_checks = f->shadow_hits = 0;
            }
        }
        info_report("shadow: ap=%u checks=%" PRIu64 " hits=%" PRIu64
                    " candidates=%" PRIu64 " mapped=%" PRIu64
                    " replaced=%" PRIu64 " reads=%" PRIu64 " faults=%" PRIu64
                    " failed=%" PRIu64, ap, checks, hits, p->candidates,
                    p->mapped, p->replaced, p->reads, p->window.faults, p->failed);
        if (p->ready) {
            if (cfg->verify) {
                sinapis_shadow_destroy(&p->window);
            } else {
                sinapis_shadow_release(&p->window);
            }
        }
    }
    g_clear_pointer(&cfg->probes, g_free);
#ifdef CONFIG_WIN32
    if (!cfg->observe) {
        CloseHandle((HANDLE)cfg->file);
    }
#endif
    memory_region_unref(cfg->ram);
}

void sinapis_tcg_shadow_register(MemoryRegion *ram, unsigned ap_count)
{
    SinapisShadowConfig *cfg = &sinapis_shadow;
    const char *mode = g_getenv("SINAPIS_TCG_SHADOW");
    const char *addr = g_getenv("SINAPIS_TCG_SHADOW_BASE");
    RAMBlock *rb = ram->ram_block;

    if (!mode) {
        return;
    }
    cfg->fast = !strcmp(mode, "fastread") || !strcmp(mode, "fastverify");
    cfg->observe = !strcmp(mode, "observe");
    cfg->verify = !strcmp(mode, "verify");
    if (!cfg->fast && !cfg->observe && !cfg->verify && strcmp(mode, "read")) {
        return;
    }
    if (!ap_count || (cfg->verify && ap_count != 1) ||
        (ap_count > 1 && tlb_flush_mode() == 1)) {
        warn_report("shadow: require synchronized TLBs and single AP for verify");
        return;
    }
    if (!addr || qemu_strtou64(addr, NULL, 0, &cfg->base) ||
        cfg->base % SINAPIS_SHADOW_PAGE || cfg->base >= (1ULL << 48) ||
        TARGET_PAGE_BITS != 14 || !rb || !memory_region_is_ram(ram) ||
        memory_region_is_ram_device(ram) || memory_region_has_guest_memfd(ram) ||
        qemu_ram_get_used_length(rb) != qemu_ram_get_max_length(rb)) {
        warn_report("shadow: require a 16 KiB aligned base and fixed AP RAM");
        return;
    }
    if (!cfg->observe) {
#ifdef CONFIG_WIN32
        if (ram->align != SINAPIS_SHADOW_GUARD || !sinapis_memory_section(ram)) {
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
        cfg->file = fd;
        cfg->file_start = qemu_ram_get_fd_offset(rb);
#endif
    }
    cfg->ap_count = ap_count;
    cfg->ram = ram;
    qemu_add_vm_change_state_handler(sinapis_shadow_vm_changed, cfg);
}

static bool sinapis_probe_ld8(CPUState *cpu, MMULookupLocals *l, uint64_t *out)
{
    SinapisShadowConfig *cfg = &sinapis_shadow;
    unsigned ap = cpu->cpu_index;
    MMULookupPageData *page = &l->page[0];
    uint64_t delta = page->addr - cfg->base;
    unsigned slot = delta / SINAPIS_SHADOW_PAGE;
    unsigned within = delta % SINAPIS_SHADOW_PAGE;

    if (!cfg->probes || ap >= cfg->ap_count || current_cpu != cpu ||
        !qemu_cpu_is_self(cpu) ||
        delta > SINAPIS_SHADOW_SIZE - 8 || (within & 7) || page->flags ||
        (l->memop & (MO_BSWAP | MO_SIZE)) != MO_LEUQ ||
        page->full->lg_page_size < 14 || page->full->tlb_fill_flags ||
        page->full->section->mr != cfg->ram || page->full->section->readonly ||
        cpu->singlestep_enabled || !QTAILQ_EMPTY(&cpu->watchpoints) ||
        /* TCG always tracks code writes. No store uses this window. */
        (memory_region_get_dirty_log_mask(cfg->ram) & DIRTY_CLIENTS_NOCODE)) {
        return false;
    }
    SinapisProbe *p = &cfg->probes[ap];
    p->candidates++;
    if (cfg->observe || p->failed) {
        return false;
    }
    RAMBlock *rb = cfg->ram->ram_block;
    uint64_t length = qemu_ram_get_used_length(rb);
    uint64_t offset = (uintptr_t)page->haddr -
                      (uintptr_t)qemu_ram_get_host_addr(rb) - within;
    if (length < SINAPIS_SHADOW_PAGE || offset > length - SINAPIS_SHADOW_PAGE ||
        offset % SINAPIS_SHADOW_PAGE || offset > UINT64_MAX - cfg->file_start) {
        return false;
    }
    if (!p->ready) {
        /* Cold APs do not allocate placeholders. Only the single-AP fault
         * injection mode may install a process-wide exception handler. */
        p->ready = cfg->verify ? sinapis_shadow_init(&p->window) :
                   sinapis_shadow_platform_init(&p->window, false);
        if (!p->ready) {
            p->failed++;
            return false;
        }
        memset(p->offsets, 0xff, sizeof(p->offsets));
    }
    if (p->offsets[slot] != offset) {
        bool replace = p->offsets[slot] != UINT64_MAX;
        if (replace && cfg->fast) {
            /* This AP's MMU modes share a slot, but not read permissions. */
            for (int i = 0; i < NB_MMU_MODES; i++) {
                sinapis_shadow_forget(cpu_tlb_fast(cpu, i), page->addr);
            }
        }
        if (replace && cfg->verify) {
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
        uint64_t pos = cfg->file_start + offset;
        bool ok = cfg->verify ?
                  sinapis_shadow_map(&p->window, slot, cfg->file, pos) :
                  sinapis_shadow_map_view(&p->window, slot, cfg->file, pos);
        if (!ok) {
            if (cfg->fast) {
                sinapis_drop_aliases(cpu);
            }
            p->failed++;
            return false;
        }
        p->offsets[slot] = offset;
        p->mapped++;
        if (replace) {
            p->replaced++;
            if (cfg->verify) {
                return false;
            }
        }
    }
    if (!sinapis_shadow_load64(p->window.base + delta, out)) {
        p->failed++;
        return false;
    }
    if (cfg->fast) {
        CPUTLBEntry *entry = tlb_entry(cpu, l->mmu_idx, page->addr);
        uintptr_t tag = page->addr - within;
        /* Never promote a helper-only lookup (MMIO, flags, subpage, etc.).
         * The current direct-mapped entry must authorize this exact read. */
        if (entry->addr_read == tag &&
            entry->addend + page->addr == (uintptr_t)page->haddr) {
            CPUTLBDescFast *f = cpu_tlb_fast(cpu, l->mmu_idx);
            f->shadow_base = cfg->base;
            f->shadow_addend = (uintptr_t)p->window.base - cfg->base;
            f->shadow_valid[slot / 64] |= UINT64_C(1) << (slot & 63);
        }
    }
    p->reads++;
    return true;
}
