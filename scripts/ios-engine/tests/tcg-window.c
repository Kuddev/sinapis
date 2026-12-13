/* SPDX-License-Identifier: MIT
 * Standalone host probe. Replace a 16 KiB slot at base + 16 KiB four times.
 * Use a private test section, never live guest RAM. Exit 77 if unsupported.
 */
#ifndef _WIN32
#define _GNU_SOURCE
#include <sys/mman.h>
#include <unistd.h>
#else
#define NTDDI_VERSION 0x0a000005
#include <windows.h>
#endif
#include <stdint.h>
#include <stdio.h>

enum { sector = 4096, slot = 4 * sector, region = 4 * slot };

static int coherent(volatile uint8_t *base, volatile uint8_t *alias, unsigned offset)
{
    for (unsigned i = 0; i < slot; i += sector) {
        unsigned index = (offset + i) / sector;
        if (alias[i] != index) {
            return 0;
        }
        alias[i + sector - 1] = 100 + index;
        if (base[offset + i + sector - 1] != 100 + index) {
            return 0;
        }
    }
    return 1;
}

int main(void)
{
    uint8_t *base, *window, *target;
#ifdef _WIN32
    HMODULE kernel = GetModuleHandleW(L"kernelbase.dll");
    HANDLE process = GetCurrentProcess();
    SYSTEM_INFO info;
    GetSystemInfo(&info);
    if (!kernel || info.dwPageSize != sector || info.dwAllocationGranularity != region) {
        return 77;
    }
    __typeof__(&VirtualAlloc2) reserve =
        (void *)GetProcAddress(kernel, "VirtualAlloc2");
    __typeof__(&MapViewOfFile3) replace =
        (void *)GetProcAddress(kernel, "MapViewOfFile3");
    __typeof__(&UnmapViewOfFile2) unmap =
        (void *)GetProcAddress(kernel, "UnmapViewOfFile2");
    if (!reserve || !replace || !unmap) {
        return 77;
    }
    HANDLE section = CreateFileMappingW(INVALID_HANDLE_VALUE, NULL, PAGE_READWRITE,
                                        0, region, NULL);
    if (!section) {
        return 1;
    }
    base = MapViewOfFile(section, FILE_MAP_WRITE, 0, 0, region);
    window = reserve(process, NULL, region, MEM_RESERVE | MEM_RESERVE_PLACEHOLDER,
                     PAGE_NOACCESS, NULL, 0);
    if (!base || !window) {
        return 1;
    }
    if (!VirtualFree(window, slot, MEM_RELEASE | MEM_PRESERVE_PLACEHOLDER) ||
        !VirtualFree(window + slot, slot, MEM_RELEASE | MEM_PRESERVE_PLACEHOLDER)) {
        fprintf(stderr, "split: %lu\n", GetLastError());
        return 77;
    }
#else
    if (sysconf(_SC_PAGESIZE) != sector) {
        return 77;
    }
    int fd = memfd_create("tcg-window", MFD_CLOEXEC);
    if (fd < 0 || ftruncate(fd, region)) {
        return 1;
    }
    base = mmap(NULL, region, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    window = mmap(NULL, region, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
    if (base == MAP_FAILED || window == MAP_FAILED) {
        return 1;
    }
#endif
    target = window + slot;
    for (unsigned i = 0; i < region; i += sector) {
        base[i] = i / sector;
    }
    for (unsigned off = 0; off < region; off += slot) {
#ifdef _WIN32
        if (replace(section, process, target, off, slot, MEM_REPLACE_PLACEHOLDER,
                    PAGE_READWRITE, NULL, 0) != target) {
            fprintf(stderr, "replace at %u: %lu\n", off, GetLastError());
            return 77;
        }
#else
        /* MAP_FIXED only replaces a slot inside our own reserved interval. */
        if (mmap(target, slot, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_FIXED,
                 fd, off) != target) {
            return 1;
        }
#endif
        if (!coherent(base, target, off)) {
            return 1;
        }
#ifdef _WIN32
        if (!unmap(process, target, MEM_PRESERVE_PLACEHOLDER)) {
            return 1;
        }
#else
        if (mmap(target, slot, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED,
                 -1, 0) != target) {
            return 1;
        }
#endif
    }
#ifdef _WIN32
    if (!VirtualFree(window, region, MEM_RELEASE | MEM_COALESCE_PLACEHOLDERS) ||
        !VirtualFree(window, 0, MEM_RELEASE) || !UnmapViewOfFile(base) ||
        !CloseHandle(section)) {
        return 1;
    }
#else
    if (munmap(window, region) || munmap(base, region) || close(fd)) {
        return 1;
    }
#endif
    puts("4 replacements, 16 coherent sectors");
    return 0;
}
