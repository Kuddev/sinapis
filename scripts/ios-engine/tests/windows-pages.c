/* SPDX-License-Identifier: GPL-2.0-or-later */
#include "../../../engine/qemu/backends/sinapis-windows-pages.h"
#include <stdio.h>

int main(void)
{
    const SIZE_T bytes = 64 * 1024 * 1024, stride = 16 * 1024;
    SYSTEM_INFO info;
    LARGE_INTEGER frequency, start, mapped, warmed, finish;
    GetSystemInfo(&info);
    QueryPerformanceFrequency(&frequency);
    for (int automatic = 0; automatic <= 1; automatic++) {
        HANDLE section = NULL;
        void *view = NULL;
        QueryPerformanceCounter(&start);
        bool large = automatic && sinapis_try_large_pages(bytes, info.dwPageSize, &section, &view);
        if (!large) {
            section = sinapis_section(bytes, 0);
            if (!section) {
                fprintf(stderr, "CreateFileMappingW failed: %lu\n", GetLastError());
                return 1;
            }
            view = MapViewOfFile(section, FILE_MAP_WRITE, 0, 0, bytes);
            if (!view) {
                fprintf(stderr, "MapViewOfFile failed: %lu\n", GetLastError());
                CloseHandle(section);
                return 1;
            }
        }
        QueryPerformanceCounter(&mapped);
        if (!sinapis_page_alias(section, view, info.dwPageSize)) {
            fprintf(stderr, "Renderer page alias did not observe the shared byte\n");
            UnmapViewOfFile(view);
            CloseHandle(section);
            return 1;
        }
        volatile uint8_t *ram = view;
        for (SIZE_T offset = 0; offset < bytes; offset += stride) {
            ram[offset] = 1;
        }
        QueryPerformanceCounter(&warmed);
        uint32_t sum = 0;
        for (unsigned pass = 0; pass < 128; pass++) {
            for (SIZE_T offset = 0; offset < bytes; offset += stride) {
                sum += ram[offset];
            }
        }
        QueryPerformanceCounter(&finish);
        printf("mode=%s pages=%s alloc_ms=%.3f warm_ms=%.3f ns_per_touch=%.2f\n",
               automatic ? "auto" : "off", large ? "large" : "ordinary",
               (mapped.QuadPart - start.QuadPart) * 1000.0 / frequency.QuadPart,
               (warmed.QuadPart - mapped.QuadPart) * 1000.0 / frequency.QuadPart,
               (finish.QuadPart - warmed.QuadPart) * 1e9 / frequency.QuadPart / (128 * bytes / stride));
        UnmapViewOfFile(view);
        CloseHandle(section);
        if (sum != 128 * bytes / stride) {
            return 1;
        }
    }
    return 0;
}
