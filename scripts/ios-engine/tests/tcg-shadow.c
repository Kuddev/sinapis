/* SPDX-License-Identifier: GPL-2.0-or-later
 * Standalone synthetic probe. Exit 77 if the platform lacks 16 KiB aliases.
 */
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#include "../../../engine/qemu/include/qemu/sinapis-shadow.h"
#include <stdio.h>

#if defined(__x86_64__) && !defined(__ILP32__) && \
    (defined(__linux__) || defined(_WIN32))
#ifndef SINAPIS_SHADOW_WINDOWS
#include <pthread.h>
#include <sys/resource.h>
#include <sys/wait.h>
#endif

enum { PAGE_BYTES = SINAPIS_SHADOW_PAGE, SECTOR = 4096,
       GROUP = SINAPIS_SHADOW_GROUP * PAGE_BYTES, BYTES = 2 * GROUP };

#define CHECK(expr) do {                                                    \
    if (!(expr)) {                                                          \
        fprintf(stderr, "tcg-shadow:%d: %s\n", __LINE__, #expr);             \
        return 1;                                                           \
    }                                                                       \
} while (0)

/* Compare every lookup with a linear scan as a window fills in three
 * orders, including the last boundary just past the highest slot. */
static int check_boundaries(void)
{
    enum { n = SINAPIS_SHADOW_SLOTS + 1 };
    const unsigned steps[] = { 1, n - 1, 127 };
    for (unsigned k = 0; k < sizeof(steps) / sizeof(steps[0]); k++) {
        SinapisShadowBoundaries b = { 0 };
        bool marks[n] = { false };
        for (unsigned i = 0; i <= n; i++) {
            int last = -1;
            for (unsigned j = 0; j < n; j++) {
                if (marks[j]) {
                    last = j;
                }
                CHECK(sinapis_shadow_floor(&b, j) == last);
            }
            if (i < n) {
                unsigned at = ((i + 1) * steps[k]) % n;
                CHECK(!marks[at]);
                marks[at] = true;
                sinapis_shadow_mark(&b, at);
            }
        }
    }
    return 0;
}

#ifdef SINAPIS_SHADOW_WINDOWS
static LONG seen;

static BOOL WINAPI fail_revoke(HANDLE process, void *address, ULONG flags)
{
    (void)process;
    (void)address;
    (void)flags;
    return FALSE;
}

static LONG CALLBACK earlier_handler(EXCEPTION_POINTERS *ep)
{
    if (ep->ExceptionRecord->ExceptionCode == EXCEPTION_ACCESS_VIOLATION &&
        ep->ContextRecord->Rip == sinapis_shadow_load_pc()) {
        InterlockedIncrement(&seen);
    }
    return EXCEPTION_CONTINUE_SEARCH;
}

static DWORD WINAPI other_thread(void *p)
#else
static void earlier_handler(int sig)
{
    (void)sig;
}

static void *other_thread(void *p)
#endif
{
    uintptr_t addr = (uintptr_t)p;
    sinapis_shadow_claim(sinapis_shadow_load_pc(), addr, addr);
    return 0;
}

/* Manufacture only negative contexts. A positive result is tested with an
 * actual revoked mapping, not by invoking the handler directly. */
static int reject_unrelated(SinapisShadow *s)
{
    uintptr_t addr = (uintptr_t)s->base;
    uintptr_t pc = sinapis_shadow_load_pc();
    CHECK(!sinapis_shadow_claim(pc, addr, addr));
    CHECK(sinapis_shadow_enter(s, false));
    uint64_t value = 42;
    CHECK(!sinapis_shadow_read(s, 0, 0, &value) && value == 42);
    CHECK(!sinapis_shadow_unmap(s, 0));
    sinapis_shadow_destroy(s);
    CHECK(sinapis_shadow_instance == s);
    __atomic_store_n(&sinapis_shadow_reader, sinapis_shadow_thread(),
                     __ATOMIC_RELAXED);
    __atomic_store_n(&sinapis_shadow_armed, addr, __ATOMIC_RELEASE);
    CHECK(!sinapis_shadow_claim(pc + 1, addr, addr));
    CHECK(!sinapis_shadow_claim(pc, addr + 8, addr));
    CHECK(!sinapis_shadow_claim(pc, addr, addr + 8));
    CHECK(!sinapis_shadow_claim(pc, addr + 8, addr + 8));
#ifdef SINAPIS_SHADOW_WINDOWS
    EXCEPTION_RECORD record = {
        .ExceptionCode = EXCEPTION_ACCESS_VIOLATION,
        .ExceptionAddress = (void *)pc,
        .NumberParameters = 2,
        .ExceptionInformation = { 1, addr },
    };
    CONTEXT context = { .Rip = pc, .Rcx = addr };
    EXCEPTION_POINTERS ep = { &record, &context };
    CHECK(sinapis_shadow_exception(&ep) == EXCEPTION_CONTINUE_SEARCH);
    record.ExceptionInformation[0] = 8;
    CHECK(sinapis_shadow_exception(&ep) == EXCEPTION_CONTINUE_SEARCH);
    record.ExceptionInformation[0] = 0;
    record.ExceptionFlags = EXCEPTION_NONCONTINUABLE;
    CHECK(sinapis_shadow_exception(&ep) == EXCEPTION_CONTINUE_SEARCH);
    record.ExceptionFlags = 0;
    record.ExceptionCode = EXCEPTION_IN_PAGE_ERROR;
    CHECK(sinapis_shadow_exception(&ep) == EXCEPTION_CONTINUE_SEARCH);
    CHECK(context.Rip == pc);
    HANDLE thread = CreateThread(NULL, 0, other_thread, s->base, 0, NULL);
    CHECK(thread && WaitForSingleObject(thread, 10000) == WAIT_OBJECT_0);
    CHECK(CloseHandle(thread));
#else
    ucontext_t context = { 0 };
    greg_t *reg = context.uc_mcontext.gregs;
    siginfo_t info = { .si_code = SEGV_ACCERR, .si_addr = (void *)addr };
    reg[REG_RIP] = pc;
    reg[REG_RCX] = addr;
    reg[REG_TRAPNO] = 14;
    reg[REG_ERR] = 4 | 2;
    CHECK(!sinapis_shadow_redirect(SIGSEGV, &info, &context));
    reg[REG_ERR] = 4 | 16;
    CHECK(!sinapis_shadow_redirect(SIGSEGV, &info, &context));
    reg[REG_ERR] = 4;
    reg[REG_TRAPNO] = 13;
    CHECK(!sinapis_shadow_redirect(SIGSEGV, &info, &context));
    reg[REG_TRAPNO] = 14;
    CHECK(!sinapis_shadow_redirect(SIGBUS, &info, &context));
    info.si_code = SEGV_MAPERR;
    CHECK(!sinapis_shadow_redirect(SIGSEGV, &info, &context));
    CHECK(reg[REG_RIP] == (greg_t)pc);
    pthread_t thread;
    CHECK(!pthread_create(&thread, NULL, other_thread, s->base));
    CHECK(!pthread_join(thread, NULL));
#endif
    CHECK(__atomic_load_n(&sinapis_shadow_armed, __ATOMIC_ACQUIRE) == addr);
    __atomic_store_n(&sinapis_shadow_armed, 0, __ATOMIC_RELEASE);
    sinapis_shadow_leave();
    return 0;
}

#ifndef SINAPIS_SHADOW_WINDOWS
static int expect_segv(SinapisShadow *s, bool write_access)
{
    pid_t child = fork();
    CHECK(child >= 0);
    if (!child) {
        struct rlimit no_core = { 0, 0 };
        uint64_t value;
        if (setrlimit(RLIMIT_CORE, &no_core)) {
            _exit(2);
        }
        if (write_access) {
            *(volatile uint64_t *)s->base = 7;
        } else {
            /* Same load site, but a live slot must not be armed. */
            if (mprotect(s->base, PAGE_BYTES, PROT_NONE)) {
                _exit(2);
            }
            sinapis_shadow_read(s, 0, 0, &value);
        }
        _exit(3);
    }
    int status;
    CHECK(waitpid(child, &status, 0) == child);
    CHECK(WIFSIGNALED(status) && WTERMSIG(status) == SIGSEGV);
    return 0;
}
#endif

/* Link this probe with -Wl,--wrap=mmap -DTEST_GROUP_ONLY on Linux to
 * emulate a host that rejects 16 KiB section views. */
#if defined(TEST_GROUP_ONLY) && !defined(SINAPIS_SHADOW_WINDOWS)
void *__real_mmap(void *, size_t, int, int, int, off_t);
void *__wrap_mmap(void *addr, size_t size, int prot, int flags, int fd, off_t off)
{
    if (size == PAGE_BYTES && (flags & MAP_SHARED) && (flags & MAP_FIXED)) {
        return MAP_FAILED;
    }
    return __real_mmap(addr, size, prot, flags, fd, off);
}
#endif

static int permission_cycle(intptr_t file, uint8_t *base, bool grouped)
{
    unsigned count = grouped ? SINAPIS_SHADOW_GROUP : 1;
    unsigned slot = SINAPIS_SHADOW_SLOTS - count;
    SinapisShadow s = { .group64 = grouped };
    CHECK(sinapis_shadow_platform_init(&s, false));
    uint8_t *view = s.base + slot * PAGE_BYTES;
    CHECK(!sinapis_shadow_protect_view(&s, slot, true));
    CHECK(!sinapis_shadow_protect_view(&s, SINAPIS_SHADOW_SLOTS, false));
    CHECK(sinapis_shadow_map_view(&s, slot, file, GROUP, true));
    if (grouped) {
        CHECK(!sinapis_shadow_protect_view(&s, slot + 1, false));
    }
    for (unsigned i = 0; i < 8; i++) {
        bool writable = i & 1;
        CHECK(sinapis_shadow_protect_view(&s, slot, writable));
        for (unsigned j = 0; j < count * PAGE_BYTES; j += SECTOR) {
#ifdef SINAPIS_SHADOW_WINDOWS
            MEMORY_BASIC_INFORMATION mem;
            CHECK(VirtualQuery(view + j, &mem, sizeof(mem)) &&
                  mem.Protect == (writable ? PAGE_READWRITE : PAGE_READONLY));
#endif
            volatile uint64_t *alias = (volatile uint64_t *)(view + j);
            volatile uint64_t *backing = (volatile uint64_t *)(base + GROUP + j);
            uint64_t value = i * GROUP + j;
            if (writable) {
                *alias = value;
            } else {
                *backing = value;
            }
            CHECK(*alias == value && *backing == value);
        }
    }
    CHECK(sinapis_shadow_map_view(&s, slot, file, 0, false));
    CHECK(!sinapis_shadow_protect_view(&s, slot, true));
    CHECK(sinapis_shadow_revoke(&s, slot));
    CHECK(!sinapis_shadow_protect_view(&s, slot, false));
    sinapis_shadow_release(&s);
    return 0;
}

static int grouped_window(intptr_t file, uint8_t *base)
{
    static const unsigned slots[] = { 508, 0, 4, 252, 256, 252, 508 };
    SinapisShadow s = { .group64 = true };
    CHECK(sinapis_shadow_platform_init(&s, false));
    CHECK(!sinapis_shadow_map_view(&s, 1, file, 0, true));
    for (unsigned i = 0; i < sizeof(slots) / sizeof(slots[0]); i++) {
        unsigned slot = slots[i], off = (i & 1) * GROUP;
        uint8_t *view = s.base + slot * PAGE_BYTES;
        CHECK(sinapis_shadow_map_view(&s, slot, file, off, true));
        CHECK(!sinapis_shadow_revoke(&s, slot + 1));
        for (unsigned j = 0; j < GROUP; j += SECTOR) {
            *(volatile uint64_t *)(view + j) = i * GROUP + j;
            CHECK(*(volatile uint64_t *)(base + off + j) == i * GROUP + j);
        }
        off ^= GROUP;
        CHECK(sinapis_shadow_map_view(&s, slot, file, off, false));
        for (unsigned j = SECTOR - 8; j < GROUP; j += SECTOR) {
            *(volatile uint64_t *)(base + off + j) = i * GROUP + j;
            CHECK(*(volatile uint64_t *)(view + j) == i * GROUP + j);
        }
#ifdef SINAPIS_SHADOW_WINDOWS
        MEMORY_BASIC_INFORMATION mem;
        CHECK(sinapis_shadow_floor(&s.boundaries, slot + 3) == (int)slot);
        CHECK(sinapis_shadow_floor(&s.boundaries, slot + 4) == (int)slot + 4);
        CHECK(VirtualQuery(view + GROUP - 1, &mem, sizeof(mem)) &&
              mem.Protect == PAGE_READONLY);
#endif
    }
    CHECK(!sinapis_shadow_map_view(&s, 508, file, PAGE_BYTES, true));
    CHECK(s.state[508] == SINAPIS_SHADOW_EMPTY && !s.disabled);
    CHECK(!sinapis_shadow_map_view(&s, 508, file, BYTES, false));
    sinapis_shadow_release(&s);
#ifdef SINAPIS_SHADOW_WINDOWS
    MEMORY_BASIC_INFORMATION mem;
    CHECK(VirtualQuery(s.reservation, &mem, sizeof(mem)) && mem.State == MEM_FREE);
    for (unsigned slot = 0; slot <= SINAPIS_SHADOW_SLOTS; slot += 4) {
        CHECK(VirtualQuery(s.base + slot * PAGE_BYTES, &mem, sizeof(mem)) &&
              mem.State == MEM_FREE);
    }
#endif
    return 0;
}

static int sparse_window(intptr_t file, uint8_t *base)
{
    static const unsigned slots[] = { 511, 127, 0, 128, 126, 510, 127 };
    SinapisShadow s = { 0 };
    CHECK(sinapis_shadow_platform_init(&s, false));
    CHECK(sinapis_shadow_map_view(&s, 127, file, PAGE_BYTES, true));
    *(volatile uint64_t *)(s.base + 127 * PAGE_BYTES) = 0xfeed;
    CHECK(*(volatile uint64_t *)(base + PAGE_BYTES) == 0xfeed);
#ifdef SINAPIS_SHADOW_WINDOWS
    HANDLE proc = GetCurrentProcess(), ro;
    CHECK(!s.veh);
    CHECK(DuplicateHandle(proc, (HANDLE)file, proc, &ro, SECTION_MAP_READ,
                          FALSE, 0));
    file = (intptr_t)ro;
#endif
    for (unsigned i = 0; i < sizeof(slots) / sizeof(slots[0]); i++) {
        unsigned offset = (i % 4) * PAGE_BYTES;
        uint64_t value;
        *(uint64_t *)(base + offset) = i + 1;
        CHECK(sinapis_shadow_map_view(&s, slots[i], file, offset, false));
        CHECK(sinapis_shadow_load64(s.base + slots[i] * PAGE_BYTES, &value));
        CHECK(value == i + 1);
    }
    CHECK(!sinapis_shadow_map_view(&s, 37, file, BYTES, false));
#ifdef SINAPIS_SHADOW_WINDOWS
    CHECK(CloseHandle(ro));
    CHECK(sinapis_shadow_floor(&s.boundaries, 37) == 37);
    CHECK(sinapis_shadow_floor(&s.boundaries, 39) == 38);
    CHECK(sinapis_shadow_floor(&s.boundaries, 126) == 126);
    CHECK(sinapis_shadow_floor(&s.boundaries, 130) == 129);
    CHECK(sinapis_shadow_floor(&s.boundaries, 509) == 129);
    CHECK(sinapis_shadow_floor(&s.boundaries, 510) == 510);
    CHECK(sinapis_shadow_floor(&s.boundaries, 512) == 512);
#endif
    sinapis_shadow_release(&s);
#ifdef SINAPIS_SHADOW_WINDOWS
    MEMORY_BASIC_INFORMATION mem;
    CHECK(VirtualQuery(s.reservation, &mem, sizeof(mem)) && mem.State == MEM_FREE);
    for (unsigned i = 0; i <= SINAPIS_SHADOW_SLOTS; i++) {
        CHECK(VirtualQuery(s.base + i * PAGE_BYTES, &mem, sizeof(mem)) &&
              mem.State == MEM_FREE);
    }
#endif
    return 0;
}

int main(int argc, char **argv)
{
    SinapisShadow s = { 0 }, other = { 0 };
    bool groups_only = argc == 2 && !strcmp(argv[1], "--group64");
    bool automatic = argc == 2 && !strcmp(argv[1], "--auto");
    CHECK(argc == 1 || groups_only || automatic);
    CHECK(!check_boundaries());
    uint64_t value = 42;
    CHECK(!sinapis_shadow_read(&s, 0, 0, &value));
#ifdef SINAPIS_SHADOW_WINDOWS
    void *first = AddVectoredExceptionHandler(1, earlier_handler);
    CHECK(first);
    HANDLE section = CreateFileMappingW(INVALID_HANDLE_VALUE, NULL,
                                        PAGE_READWRITE, 0, BYTES, NULL);
    CHECK(section);
    intptr_t file = (intptr_t)section;
    uint8_t *base = MapViewOfFile(section, FILE_MAP_WRITE, 0, 0, BYTES);
    CHECK(base);
#else
    struct sigaction old, current, action = { .sa_handler = earlier_handler };
    sigemptyset(&action.sa_mask);
    CHECK(!sigaction(SIGSEGV, &action, &old));
    CHECK(!sinapis_shadow_init(&s));
    CHECK(!sigaction(SIGSEGV, NULL, &current));
    CHECK(current.sa_handler == earlier_handler);
    CHECK(!sigaction(SIGSEGV, &old, NULL));
    int file = memfd_create("tcg-shadow", MFD_CLOEXEC);
    CHECK(file >= 0 && !ftruncate(file, BYTES));
    uint8_t *base = mmap(NULL, BYTES, PROT_READ | PROT_WRITE, MAP_SHARED, file, 0);
    CHECK(base != MAP_FAILED);
#endif
    if (automatic) {
        memset(base, 0x5a, BYTES);
        CHECK(!sinapis_shadow_view_size(file, 0, GROUP - 1, 0, false));
        CHECK(!sinapis_shadow_view_size(file, UINT64_MAX, BYTES, 0, false));
        CHECK(!sinapis_shadow_view_size(-1, 0, BYTES, 0, false));
        for (int rw = 0; rw <= 1; rw++) {
            unsigned size = sinapis_shadow_view_size(file, 0, BYTES, 0, rw);
            CHECK(size == PAGE_BYTES || size == GROUP);
#ifdef TEST_GROUP_ONLY
            CHECK(size == GROUP);
#endif
            unsigned unaligned = sinapis_shadow_view_size(file, 0, BYTES,
                                                          PAGE_BYTES, rw);
            CHECK(unaligned == (size == GROUP ? 0 : PAGE_BYTES));
            printf("tcg-shadow: rw=%d view_kib=%u\n", rw, size / 1024);
            groups_only = size == GROUP;
        }
        for (unsigned i = 0; i < BYTES; i++) {
            CHECK(base[i] == 0x5a);
        }
    }
    CHECK(!grouped_window(file, base));
    CHECK(!permission_cycle(file, base, true));
    puts("tcg-shadow: grouped 64 KiB views, replacement and revocation passed");
    if (groups_only) {
#ifdef SINAPIS_SHADOW_WINDOWS
        CHECK(RemoveVectoredExceptionHandler(first));
        CHECK(UnmapViewOfFile(base) && CloseHandle(section));
#else
        CHECK(!munmap(base, BYTES) && !close(file));
#endif
        return 0;
    }
    if (!sinapis_shadow_init(&s)) {
        fprintf(stderr, "tcg-shadow: unsupported window or existing handler\n");
        return 77;
    }
    CHECK(!sinapis_shadow_init(&s) && !sinapis_shadow_init(&other));
    CHECK(!sinapis_shadow_read(&other, 0, 0, &value));
    CHECK(!sinapis_shadow_map(&s, 512, file, 0));
    CHECK(!sinapis_shadow_unmap(&s, 512));
    CHECK(!sinapis_shadow_read(&s, 512, 0, &value));
    CHECK(!sinapis_shadow_read(&s, 0, 0, &value) && !s.faults && value == 42);
    CHECK(!reject_unrelated(&s));
    for (unsigned slot = 0; slot < 512; slot++) {
        unsigned off = (slot / 4 % 4) * PAGE_BYTES;
        if (!sinapis_shadow_map(&s, slot, file, off)) {
#ifdef SINAPIS_SHADOW_WINDOWS
            DWORD error = GetLastError();
            fprintf(stderr, "slot %u offset %u: %lu\n", slot, off, error);
            sinapis_shadow_destroy(&s);
            if (slot < 16 && (error == ERROR_MAPPED_ALIGNMENT ||
                              error == ERROR_INVALID_PARAMETER)) {
                return 77;
            }
#endif
            return 1;
        }
        for (unsigned i = 0; i < PAGE_BYTES; i += SECTOR) {
            for (unsigned tail = 0; tail <= 1; tail++) {
                unsigned pos = i + tail * (SECTOR - 8);
                uint64_t stamp = UINT64_C(0xdeadbeef00000000) + off + pos + slot;
                *(uint64_t *)(base + off + pos) = stamp;
                CHECK(sinapis_shadow_read(&s, slot, pos, &value));
                CHECK(value == stamp);
            }
        }
    }
    value = 42;
    CHECK(!sinapis_shadow_read(&s, 0, 1, &value));
    CHECK(!sinapis_shadow_read(&s, 0, PAGE_BYTES - 4, &value));
    CHECK(!sinapis_shadow_read(&s, 0, PAGE_BYTES, &value));
    CHECK(!sinapis_shadow_read(&s, 0, UINT32_MAX - 7, &value));
    CHECK(!sinapis_shadow_read(&s, 0, 0, NULL) && value == 42);
#ifdef SINAPIS_SHADOW_WINDOWS
    MEMORY_BASIC_INFORMATION mem;
    CHECK(VirtualQuery(s.base, &mem, sizeof(mem)) && mem.Protect == PAGE_READONLY);
#else
    fprintf(stderr, "tcg-shadow: expecting SIGSEGV from two isolated children\n");
    CHECK(!expect_segv(&s, true));
    CHECK(!expect_segv(&s, false));
#endif
    for (unsigned slot = 0; slot < 512; slot++) {
        CHECK(sinapis_shadow_unmap(&s, slot));
        CHECK(!sinapis_shadow_read(&s, slot, PAGE_BYTES - 8, &value));
        CHECK(value == 42 && s.faults == slot + 1 && !s.disabled);
        CHECK(sinapis_shadow_unmap(&s, slot));
        CHECK(!sinapis_shadow_read(&s, slot, 0, &value));
        CHECK(value == 42 && s.faults == slot + 1);
    }
#ifdef SINAPIS_SHADOW_WINDOWS
    CHECK(seen == 512);
#endif
    for (unsigned i = 0; i < 4; i++) {
        CHECK(sinapis_shadow_map(&s, 1, file, i * PAGE_BYTES));
        CHECK(sinapis_shadow_read(&s, 1, 0, &value));
        CHECK(value == *(uint64_t *)(base + i * PAGE_BYTES));
    }
    CHECK(!sinapis_shadow_map(&s, 1, file, SECTOR));
    value = 42;
    CHECK(!sinapis_shadow_read(&s, 1, 0, &value));
    CHECK(!sinapis_shadow_map(&s, 1, -1, 0));
    CHECK(!sinapis_shadow_map(&s, 1, file, BYTES));
    CHECK(!sinapis_shadow_map(&s, 1, file, UINT64_MAX - PAGE_BYTES + 1));
    CHECK(!sinapis_shadow_read(&s, 1, 0, &value));
    CHECK(value == 42 && s.faults == 512);
    CHECK(!sparse_window(file, base));
    CHECK(!permission_cycle(file, base, false));
    CHECK(sinapis_shadow_map(&s, 511, file, 0));
#ifdef SINAPIS_SHADOW_WINDOWS
    uint8_t *last = s.base + 511 * PAGE_BYTES;
    s.unmap2 = fail_revoke;
    CHECK(!sinapis_shadow_unmap(&s, 511) && s.disabled);
    CHECK(!sinapis_shadow_read(&s, 511, 0, &value) && value == 42);
    CHECK(!sinapis_shadow_map(&s, 0, file, 0));
#endif
    sinapis_shadow_destroy(&s);
    sinapis_shadow_destroy(&s);
    CHECK(!sinapis_shadow_read(&s, 511, 0, &value));
#ifdef SINAPIS_SHADOW_WINDOWS
    CHECK(VirtualQuery(last, &mem, sizeof(mem)) && mem.State == MEM_FREE);
#else
    CHECK(!sigaction(SIGSEGV, NULL, &current));
    CHECK(current.sa_handler == old.sa_handler);
#endif
    CHECK(sinapis_shadow_init(&other));
    CHECK(sinapis_shadow_map(&other, 0, file, 0));
#ifndef SINAPIS_SHADOW_WINDOWS
    /* A later owner of SIGSEGV must survive both a miss and destruction. */
    CHECK(sinapis_shadow_unmap(&other, 0));
    CHECK(!sigaction(SIGSEGV, &action, NULL));
    CHECK(!sinapis_shadow_read(&other, 0, 0, &value));
    CHECK(other.disabled && !other.faults && value == 42);
#endif
    sinapis_shadow_destroy(&other);
#ifdef SINAPIS_SHADOW_WINDOWS
    CHECK(RemoveVectoredExceptionHandler(first));
    CHECK(UnmapViewOfFile(base) && CloseHandle(section));
#else
    CHECK(!sigaction(SIGSEGV, NULL, &current));
    CHECK(current.sa_handler == earlier_handler);
    CHECK(!sigaction(SIGSEGV, &old, NULL));
    CHECK(!munmap(base, BYTES) && !close(file));
#endif
    puts("tcg-shadow: 512 slots, 4096 edge loads, 512 precise read faults");
    return 0;
}
#else
int main(void)
{
    return 77;
}
#endif
