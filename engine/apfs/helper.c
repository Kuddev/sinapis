/* SPDX-License-Identifier: GPL-2.0-only
 * A private APFS image session using LKL's native host backend. No host mount,
 * kernel driver, shell, physical disk or network interface is exposed.
 */
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <lkl.h>
#include <lkl_host.h>
#ifdef _WIN32
#include <windows.h>
#include <io.h>
#include <wchar.h>
#else
#include <sys/file.h>
#include <sys/uio.h>
#include <unistd.h>
#endif

#define MAX_PATH_BYTES 4096
#define MAX_DATA_BYTES (8ULL << 30)
#define IO_BUFFER_BYTES (256U * 1024U)
#define MAX_DIR_ENTRIES 16384U
#define MAX_PARTITION_INDEX 128U
#define MAX_VOLUME_INDEX 128U

static uint64_t g_slice_offset = 0;
static uint64_t g_slice_size = 0;

static int slice_get_capacity(struct lkl_disk disk, unsigned long long *res) {
    unsigned long long backing = 0;
    int ret = lkl_dev_blk_ops.get_capacity(disk, &backing);
    if (ret < 0) return ret;
    if (g_slice_offset > backing || g_slice_size > backing - g_slice_offset) {
        return -LKL_EINVAL;
    }
    *res = (unsigned long long)g_slice_size;
    return 0;
}

static int slice_request(struct lkl_disk disk, struct lkl_blk_req *req) {
    if (req->type == LKL_DEV_BLK_TYPE_READ || req->type == LKL_DEV_BLK_TYPE_WRITE) {
        uint64_t total = 0;
        for (int i = 0; i < req->count; ++i) {
            uint64_t len = (uint64_t)req->buf[i].iov_len;
            if (len > g_slice_size - total) return LKL_DEV_BLK_STATUS_IOERR;
            total += len;
        }
        uint64_t max_sector = g_slice_size / 512ULL;
        if ((uint64_t)req->sector > max_sector) return LKL_DEV_BLK_STATUS_IOERR;
        uint64_t byte_off = (uint64_t)req->sector * 512ULL;
        if (total > g_slice_size - byte_off) return LKL_DEV_BLK_STATUS_IOERR;
        struct lkl_blk_req shifted = *req;
        shifted.sector += (unsigned long long)(g_slice_offset / 512ULL);
        return lkl_dev_blk_ops.request(disk, &shifted);
    }
    return lkl_dev_blk_ops.request(disk, req);
}

static struct lkl_dev_blk_ops g_slice_blk_ops = {
    .get_capacity = slice_get_capacity,
    .request = slice_request,
};

static uint32_t get32(const unsigned char *p) {
    return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24;
}
static uint64_t get64(const unsigned char *p) { return (uint64_t)get32(p) | (uint64_t)get32(p + 4) << 32; }
static void put32(unsigned char *p, uint32_t n) { for (int i = 0; i < 4; ++i) p[i] = n >> (i * 8); }
static void put64(unsigned char *p, uint64_t n) { for (int i = 0; i < 8; ++i) p[i] = n >> (i * 8); }

static int read_exact(void *p, size_t n) { return fread(p, 1, n, stdin) == n ? 0 : -1; }
static int respond(int code, uint64_t size) {
    unsigned char reply[12];
    put32(reply, (uint32_t)code); put64(reply + 4, size);
    if (fwrite(reply, 1, sizeof(reply), stdout) != sizeof(reply)) return -1;
    return fflush(stdout) == 0 ? 0 : -1;
}

static int valid_path(const char *name) {
    if (name[0] != '/' || strchr(name, '\\')) return 0;
    for (const char *p = name; *p; ++p) {
        if ((unsigned char)*p < 32) return 0;
        if (*p == '/' && p[1] == '.' && (p[2] == '/' || !p[2] || (p[2] == '.' && (p[3] == '/' || !p[3])))) return 0;
    }
    return 1;
}

/* Buffer one complete listing so a late filesystem error never looks like EOF. */
static int read_directory(const char *name, char *buffer, size_t *used) {
    int fd = lkl_sys_open(name, LKL_O_RDONLY | LKL_O_DIRECTORY | LKL_O_NOFOLLOW, 0);
    if (fd < 0) return fd;
    int ret = 0;
    struct lkl_dir *dir = lkl_fdopendir(fd, &ret);
    if (!dir) {
        lkl_sys_close(fd);
        return ret;
    }
    unsigned int count = 0;
    struct lkl_linux_dirent64 *entry;
    while ((entry = lkl_readdir(dir))) {
        const char *child = entry->d_name;
        if (!strcmp(child, ".") || !strcmp(child, "..")) continue;
        size_t n = strlen(child) + 1;
        if (n == 1 || strpbrk(child, "/\\")) { ret = -LKL_EINVAL; break; }
        if (++count > MAX_DIR_ENTRIES || n > IO_BUFFER_BYTES - *used) { ret = -LKL_EOVERFLOW; break; }
        memcpy(buffer + *used, child, n);
        *used += n;
    }
    if (!ret) ret = lkl_errdir(dir);
    int close_ret = lkl_closedir(dir);
    return ret ? ret : close_ret;
}

static int session(int writable) {
    unsigned char header[20];
    char *buffer = malloc(IO_BUFFER_BYTES);
    if (!buffer) return -1;
    char name[MAX_PATH_BYTES + 1], target[MAX_PATH_BYTES + 1];
    int status = 0;
    for (;;) {
        size_t n = fread(header, 1, sizeof(header), stdin);
        if (!n && feof(stdin)) { status = 0; break; }
        if (n != sizeof(header)) { status = -1; break; }
        uint32_t op = get32(header), path_bytes = get32(header + 4), mode = get32(header + 8);
        uint64_t size = get64(header + 12);
        if (!path_bytes || path_bytes > MAX_PATH_BYTES || size > MAX_DATA_BYTES || (mode & ~07777)) { status = -1; break; }
        if (read_exact(name, path_bytes)) { status = -1; break; }
        name[path_bytes] = 0;
        if (strlen(name) != path_bytes || !valid_path(name)) { status = -1; break; }
        if (!writable && ((op >= 3 && op <= 6) || op == 9)) { status = respond(-LKL_EROFS, 0); break; }
        int ret = 0;
        if (op == 1 || op == 2) {
            if (size) { status = -1; break; }
            struct lkl_stat st;
            ret = lkl_sys_newfstatat(LKL_AT_FDCWD, name, &st, LKL_AT_SYMLINK_NOFOLLOW);
            if (ret < 0) { if (respond(ret, 0)) { status = -1; break; } continue; }
            if (op == 1) {
                unsigned char statbuf[24] = {0};
                put32(statbuf, st.st_mode); put32(statbuf + 4, st.st_uid);
                put32(statbuf + 8, st.st_gid); put64(statbuf + 16, st.st_size);
                if (respond(0, sizeof(statbuf)) || fwrite(statbuf, 1, sizeof(statbuf), stdout) != sizeof(statbuf) || fflush(stdout)) { status = -1; break; }
                continue;
            }
            if ((st.st_mode & LKL_S_IFMT) != LKL_S_IFREG || st.st_size < 0 || (uint64_t)st.st_size > MAX_DATA_BYTES) { if (respond(-LKL_EINVAL, 0)) { status = -1; break; } continue; }
            int fd = lkl_sys_open(name, LKL_O_RDONLY | LKL_O_NOFOLLOW, 0);
            if (fd < 0) { if (respond(fd, 0)) { status = -1; break; } continue; }
            if (respond(0, st.st_size)) { lkl_sys_close(fd); status = -1; break; }
            uint64_t remain = st.st_size;
            while (remain) {
                size_t amount = remain < IO_BUFFER_BYTES ? (size_t)remain : IO_BUFFER_BYTES;
                ret = lkl_sys_read(fd, buffer, amount);
                if (ret <= 0 || fwrite(buffer, 1, ret, stdout) != (size_t)ret) { lkl_sys_close(fd); free(buffer); return -1; }
                remain -= ret;
            }
            lkl_sys_close(fd);
            if (fflush(stdout)) { status = -1; break; }
            continue;
        }
        if (op == 10) {
            if (size || mode) { status = -1; break; }
            size_t used = 0;
            ret = read_directory(name, buffer, &used);
            if (respond(ret, ret ? 0 : used) ||
                (!ret && used && (fwrite(buffer, 1, used, stdout) != used || fflush(stdout)))) {
                status = -1; break;
            }
            continue;
        }
        if (op == 8) {
            if (size) { status = -1; break; }
            ret = lkl_sys_readlinkat(LKL_AT_FDCWD, name, target, MAX_PATH_BYTES);
            if (ret < 0) { if (respond(ret, 0)) { status = -1; break; } continue; }
            if (respond(0, (uint64_t)ret) || (ret > 0 && fwrite(target, 1, (size_t)ret, stdout) != (size_t)ret) || fflush(stdout)) { status = -1; break; }
            continue;
        }
        if (op == 3) {
            /* Unlink instead of truncating: stock ramdisks contain hard links. */
            ret = lkl_sys_unlink(name);
            if (ret < 0 && ret != -LKL_ENOENT) { status = respond(ret, 0); break; }
            int fd = lkl_sys_open(name, LKL_O_WRONLY | LKL_O_CREAT | LKL_O_EXCL | LKL_O_NOFOLLOW, mode);
            if (fd < 0) { status = respond(fd, 0); break; }
            uint64_t remain = size;
            while (remain) {
                size_t amount = remain < IO_BUFFER_BYTES ? (size_t)remain : IO_BUFFER_BYTES;
                if (read_exact(buffer, amount)) { lkl_sys_close(fd); lkl_sys_unlink(name); free(buffer); return -1; }
                size_t written = 0;
                while (written < amount) {
                    ret = lkl_sys_write(fd, buffer + written, amount - written);
                    if (ret <= 0) { lkl_sys_close(fd); lkl_sys_unlink(name); free(buffer); return -1; }
                    written += ret;
                }
                remain -= amount;
            }
            ret = lkl_sys_fchmod(fd, mode);
            if (!ret) ret = lkl_sys_fchown(fd, 0, 0);
            if (!ret) ret = lkl_sys_fsync(fd);
            int closed = lkl_sys_close(fd);
            if (!ret) ret = closed;
            if (ret < 0) lkl_sys_unlink(name);
        } else if (op == 4) {
            if (size) { status = -1; break; }
            ret = lkl_sys_mkdir(name, mode);
            if (ret == -LKL_EEXIST) {
                struct lkl_stat st;
                ret = lkl_sys_newfstatat(LKL_AT_FDCWD, name, &st, LKL_AT_SYMLINK_NOFOLLOW);
                if (!ret && (st.st_mode & LKL_S_IFMT) != LKL_S_IFDIR) ret = -LKL_ENOTDIR;
            }
        } else if (op == 5) {
            if (!size || size > MAX_PATH_BYTES || read_exact(target, size)) { status = -1; break; }
            target[size] = 0;
            if (strlen(target) != size) { status = -1; break; }
            ret = lkl_sys_unlink(name);
            if (!ret || ret == -LKL_ENOENT) ret = lkl_sys_symlink(target, name);
        } else if (op == 6) {
            if (size) { status = -1; break; }
            ret = lkl_sys_unlink(name);
            if (ret == -LKL_EISDIR || ret == -LKL_EPERM) ret = lkl_sys_rmdir(name);
            if (ret == -LKL_ENOENT) ret = 0;
        } else if (op == 7) {
            if (size) { status = -1; break; }
            ret = lkl_sys_sync();
        } else if (op == 9) {
            if (!size || size > MAX_PATH_BYTES || read_exact(target, size)) { status = -1; break; }
            target[size] = 0;
            if (strlen(target) != size || !valid_path(target)) { status = -1; break; }
            ret = lkl_sys_renameat(LKL_AT_FDCWD, name, LKL_AT_FDCWD, target);
            if (respond(ret, 0)) { status = -1; break; }
            continue;
        } else { status = respond(-LKL_ENOSYS, 0); break; }
        if (respond(ret, 0)) { status = -1; break; }
        if (ret < 0) { status = -1; break; }
    }
    free(buffer);
    return status;
}

static int parse_u32_decimal(const char *s, unsigned int max_val, unsigned int *out) {
    if (!s || !*s) return -1;
    unsigned long v = 0;
    for (const char *p = s; *p; ++p) {
        if (*p < '0' || *p > '9') return -1;
        v = v * 10 + (unsigned long)(*p - '0');
        if (v > max_val) return -1;
    }
    *out = (unsigned int)v;
    return 0;
}

static int parse_u64_decimal(const char *s, uint64_t *out) {
    if (!s || !*s) return -1;
    uint64_t v = 0;
    for (const char *p = s; *p; ++p) {
        if (*p < '0' || *p > '9') return -1;
        uint64_t d = (uint64_t)(*p - '0');
        if (v > (UINT64_MAX - d) / 10ULL) return -1;
        v = v * 10ULL + d;
    }
    *out = v;
    return 0;
}

static int parse_option_ascii(const char *arg, unsigned int *part, unsigned int *vol, uint64_t *offset, uint64_t *size) {
    if (!strncmp(arg, "part=", 5)) return parse_u32_decimal(arg + 5, MAX_PARTITION_INDEX, part);
    if (!strncmp(arg, "vol=", 4)) return parse_u32_decimal(arg + 4, MAX_VOLUME_INDEX, vol);
    if (!strncmp(arg, "offset=", 7)) return parse_u64_decimal(arg + 7, offset);
    if (!strncmp(arg, "size=", 5)) return parse_u64_decimal(arg + 5, size);
    return -1;
}

static void log_kernel(const char *message, int size) { fwrite(message, 1, size, stderr); }

#ifdef _WIN32
static int parse_woption(const wchar_t *arg, unsigned int *part, unsigned int *vol, uint64_t *offset, uint64_t *size) {
    char buf[64];
    size_t i = 0;
    for (; arg[i] && i + 1 < sizeof(buf); ++i) {
        if (arg[i] > 127) return -1;
        buf[i] = (char)arg[i];
    }
    if (arg[i]) return -1;
    buf[i] = 0;
    return parse_option_ascii(buf, part, vol, offset, size);
}

int wmain(int argc, wchar_t **argv) {
    if (argc < 4 || argc > 8 || wcscmp(argv[1], L"session") || (wcscmp(argv[3], L"read") && wcscmp(argv[3], L"write"))) {
        fprintf(stderr, "usage: sinapis-apfs session IMAGE read|write [part=N] [vol=M] [offset=B] [size=B]\n"); return 2;
    }
    unsigned int part = 0, vol = 0;
    uint64_t slice_offset = 0, slice_size = 0;
    for (int i = 4; i < argc; ++i) {
        if (parse_woption(argv[i], &part, &vol, &slice_offset, &slice_size) != 0) {
            fprintf(stderr, "invalid option\n"); return 2;
        }
    }
    if ((slice_offset % 512ULL) != 0 || (slice_size % 512ULL) != 0 || (slice_offset > 0 && slice_size == 0) || (slice_size > 0 && part > 0)) {
        fprintf(stderr, "invalid slice geometry\n"); return 2;
    }
    const int writable = !wcscmp(argv[3], L"write");
    struct lkl_disk disk = {0};
    /* LKL schedules one virtual CPU. Running its host threads on one allowed
       processor avoids intermittent session timeouts observed under Wine. */
    DWORD_PTR allowed, system_mask;
    HANDLE self = GetCurrentProcess();
    if (GetProcessAffinityMask(self, &allowed, &system_mask) && allowed)
        SetProcessAffinityMask(self, allowed & (0 - allowed));
    _setmode(_fileno(stdin), _O_BINARY); _setmode(_fileno(stdout), _O_BINARY);
    disk.handle = CreateFileW(argv[2], GENERIC_READ | (writable ? GENERIC_WRITE : 0), 0, NULL, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, NULL);
    if (disk.handle == INVALID_HANDLE_VALUE) { fprintf(stderr, "cannot open image: %lu\n", GetLastError()); return 1; }
#else
int main(int argc, char **argv) {
    if (argc < 4 || argc > 8 || strcmp(argv[1], "session") || (strcmp(argv[3], "read") && strcmp(argv[3], "write"))) {
        fprintf(stderr, "usage: sinapis-apfs session IMAGE read|write [part=N] [vol=M] [offset=B] [size=B]\n"); return 2;
    }
    unsigned int part = 0, vol = 0;
    uint64_t slice_offset = 0, slice_size = 0;
    for (int i = 4; i < argc; ++i) {
        if (parse_option_ascii(argv[i], &part, &vol, &slice_offset, &slice_size) != 0) {
            fprintf(stderr, "invalid option: %s\n", argv[i]); return 2;
        }
    }
    if ((slice_offset % 512ULL) != 0 || (slice_size % 512ULL) != 0 || (slice_offset > 0 && slice_size == 0) || (slice_size > 0 && part > 0)) {
        fprintf(stderr, "invalid slice geometry\n"); return 2;
    }
    const int writable = !strcmp(argv[3], "write");
    struct lkl_disk disk = {0};
    disk.fd = open(argv[2], (writable ? O_RDWR : O_RDONLY) | O_NOFOLLOW);
    if (disk.fd < 0) { perror("open image"); return 1; }
    if (flock(disk.fd, (writable ? LOCK_EX : LOCK_SH) | LOCK_NB) != 0) {
        perror("lock image");
        close(disk.fd);
        return 1;
    }
#endif
    if (slice_size > 0) {
        g_slice_offset = slice_offset;
        g_slice_size = slice_size;
        disk.ops = &g_slice_blk_ops;
    }
    lkl_host_ops.print = log_kernel;
    if (lkl_init(&lkl_host_ops) < 0) { fprintf(stderr, "cannot initialize filesystem worker\n"); return 1; }
    int id = lkl_disk_add(&disk);
    if (id < 0) { fprintf(stderr, "cannot attach image: %s\n", lkl_strerror(id)); return 1; }
    int ret = lkl_start_kernel("mem=128M loglevel=3");
    if (ret) { fprintf(stderr, "cannot start filesystem worker: %s\n", lkl_strerror(ret)); return 1; }
    char mountpoint[64];
    char opts[64];
    snprintf(opts, sizeof(opts), writable ? "readwrite,vol=%u" : "vol=%u", vol);
    ret = lkl_mount_dev(id, part, "apfs", writable ? 0 : LKL_MS_RDONLY, opts, mountpoint, sizeof(mountpoint));
    int mounted = !ret;
    int original_root = lkl_sys_open("/", LKL_O_RDONLY | LKL_O_DIRECTORY, 0);
    if (!ret && original_root < 0) ret = original_root;
    if (!ret) ret = lkl_sys_chdir(mountpoint);
    if (!ret) ret = lkl_sys_chroot(".");
    if (!ret) ret = session(writable);
    lkl_sys_sync();
    if (original_root >= 0) {
        int back = lkl_sys_fchdir(original_root);
        if (!back) back = lkl_sys_chroot(".");
        lkl_sys_close(original_root);
        if (!ret) ret = back;
    }
    if (mounted) {
        int unmounted = lkl_umount_dev(id, part, 0, 5000);
        if (!ret) ret = unmounted;
    }
    lkl_sys_halt();
    lkl_disk_remove(disk);
    lkl_cleanup();
#ifdef _WIN32
    CloseHandle(disk.handle);
#else
    close(disk.fd);
#endif
    if (ret) fprintf(stderr, "APFS operation failed: %d\n", ret);
    return ret ? 1 : 0;
}
