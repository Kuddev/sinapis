/* SPDX-License-Identifier: GPL-2.0-or-later */
/* Included in the x86-64 emitter. Published entries are immutable until
 * all translated code is quiescent and TCG recycles the entire arena.
 * A collision costs one ordinary SoftMMU site, never a missing fixup. */
enum { SINAPIS_SITE_BITS = 19 };
static SinapisFaultSite sinapis_sites[1u << SINAPIS_SITE_BITS];
static bool sinapis_sites_used;

static SinapisFaultSite *sinapis_fault_bucket(uintptr_t pc)
{
    return &sinapis_sites[(pc * UINT64_C(0x9e3779b97f4a7c15)) >>
                           (64 - SINAPIS_SITE_BITS)];
}

void sinapis_fault_sites_reset(void)
{
    if (qatomic_read(&sinapis_sites_used)) {
        memset(sinapis_sites, 0, sizeof(sinapis_sites));
        qatomic_set(&sinapis_sites_used, false);
    }
}

const SinapisFaultSite *sinapis_fault_find(uintptr_t pc)
{
    SinapisFaultSite *site = sinapis_fault_bucket(pc);
    return pc > 1 && qatomic_load_acquire(&site->pc) == pc ? site : NULL;
}

static void sinapis_fault_publish(TCGLabelQemuLdst *l, const tcg_insn_unit *slow)
{
    SinapisFaultSite *site = l->fault_site;
    site->slow_delta = slow - l->shadow_resume;
    site->addr_reg = l->addr_reg;
    site->mmu_idx = get_mmuidx(l->oi);
    site->width = memop_size(get_memop(l->oi));
    qatomic_store_release(&site->pc, (uintptr_t)l->shadow_resume);
}

/* The compare proves both that the original VA is in the current window
 * and that the scalar access is naturally aligned. The original VA stays
 * live through the MOV even when the destination aliases its register. */
static bool sinapis_out_fault_load(TCGContext *s, TCGLabelQemuLdst *l, int ofs,
                                   unsigned align, unsigned width, bool count)
{
    tcg_insn_unit *start = s->code_ptr;
    if (count) {
        tcg_out_modrm_offset(s, OPC_GRP5 | P_REXW, EXT5_INC_Ev, TCG_AREG0,
                             ofs + offsetof(CPUTLBDescFast, shadow_checks));
    }
    tcg_out_mov(s, TCG_TYPE_I64, TCG_REG_L1, l->addr_reg);
    tgen_arithi(s, ARITH_AND | P_REXW, TCG_REG_L1,
                -(1 << 23) | ((int)width - 1), 0);
    tcg_out_modrm_offset(s, OPC_CMP_GvEv | P_REXW, TCG_REG_L1, TCG_AREG0,
                         ofs + offsetof(CPUTLBDescFast, shadow_range));
    tcg_out_ld(s, TCG_TYPE_PTR, TCG_REG_L0, TCG_AREG0,
               ofs + offsetof(CPUTLBDescFast, shadow_addend));
    tcg_out_opc(s, OPC_JCC_long + JCC_JNE, 0, 0, 0);
    tcg_insn_unit *miss = s->code_ptr;
    s->code_ptr += 4;
    if (count) {
        tcg_out_modrm_offset(s, OPC_GRP5 | P_REXW, EXT5_INC_Ev, TCG_AREG0,
                             ofs + offsetof(CPUTLBDescFast, shadow_hits));
    }

    const tcg_insn_unit *pc = tcg_splitwx_to_rx(s->code_ptr);
    SinapisFaultSite *site = sinapis_fault_bucket((uintptr_t)pc);
    if (qatomic_cmpxchg(&site->pc, 0, 1)) {
        /* No relocations were added. Discard this probe before emitting
         * the regular TLB check. Never evict a reachable TB's entry. */
        s->code_ptr = start;
        return false;
    }
    qatomic_set(&sinapis_sites_used, true);
    l->label_ptr[0] = miss;
    l->fault_site = site;
    l->shadow_resume = pc;
    l->shadow_align = align;
    return true;
}
