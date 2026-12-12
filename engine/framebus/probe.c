/* SPDX-License-Identifier: Apache-2.0
 * Synthetic producer for cross-process frame ABI tests. No guest OS is used. */
#include "sinapis_frames.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <fcntl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
int main(int argc, char **argv) {
    if (argc != 2 && (argc != 3 || strcmp(argv[2], "--two-textures"))) return 2;
    int fd = open(argv[1], O_RDWR);
    struct stat st;
    if (fd < 0 || fstat(fd, &st) || st.st_size < SINAPIS_FRAME_HEADER_BYTES) return 3;
    struct sinapis_frames *frames = mmap(NULL, st.st_size, PROT_READ|PROT_WRITE, MAP_SHARED, fd, 0);
    if (frames == MAP_FAILED) return 4;
    if (frames->magic != SINAPIS_FRAME_MAGIC || frames->version != SINAPIS_FRAME_VERSION ||
        frames->header_bytes != SINAPIS_FRAME_HEADER_BYTES || frames->format != SINAPIS_FRAME_BGRA8 ||
        !frames->width || !frames->height || frames->width > 8192 || frames->height > 8192 ||
        frames->stride < frames->width * 4 || frames->slot_bytes != (uint64_t)frames->stride * frames->height ||
        (uint64_t)st.st_size != SINAPIS_FRAME_HEADER_BYTES + 3 * frames->slot_bytes) return 5;
    unsigned value;
    while (scanf("%u", &value) == 1) {
        int slot = argc == 3 ? sinapis_frame_begin_preferred(frames, 2)
                             : sinapis_frame_begin(frames);
        if (slot >= 0) {
            memset(sinapis_frame_pixels(frames, slot), value & 255, frames->slot_bytes);
            frames->slots[slot].dirty_count = 1;
            frames->slots[slot].dirty[0] = (struct sinapis_dirty_rect){0, 0, frames->width, frames->height};
            sinapis_frame_commit(frames, slot, (uint64_t)value * 1000);
        }
        printf("%llu\n", (unsigned long long)atomic_load(&frames->seq));
        fflush(stdout);
    }
    munmap(frames, st.st_size);
    close(fd);
    return 0;
}
