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
#include <unistd.h>
#endif

#define MAX_PATH_BYTES 4096
#define MAX_DATA_BYTES (8ULL << 30)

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

static int session(int writable) {
    unsigned char header[20];
    char buffer[65536];
    char name[MAX_PATH_BYTES + 1], target[MAX_PATH_BYTES + 1];
    for (;;) {
        size_t n = fread(header, 1, sizeof(header), stdin);
        if (!n && feof(stdin)) return 0;
        if (n != sizeof(header)) return -1;
        uint32_t op = get32(header), path_bytes = get32(header + 4), mode = get32(header + 8);
        uint64_t size = get64(header + 12);
        if (!path_bytes || path_bytes > MAX_PATH_BYTES || size > MAX_DATA_BYTES || (mode & ~07777)) return -1;
        if (read_exact(name, path_bytes)) return -1;
        name[path_bytes] = 0;
        if (strlen(name) != path_bytes || !valid_path(name)) return -1;
        if (!writable && op >= 3 && op <= 6) return respond(-LKL_EROFS, 0);
        int ret = 0;
        if (op == 1 || op == 2) {
            if (size) return -1;
            struct lkl_stat st;
            ret = lkl_sys_newfstatat(LKL_AT_FDCWD, name, &st, LKL_AT_SYMLINK_NOFOLLOW);
            if (ret < 0) { if (respond(ret, 0)) return -1; continue; }
            if (op == 1) {
                unsigned char statbuf[24] = {0};
                put32(statbuf, st.st_mode); put32(statbuf + 4, st.st_uid);
                put32(statbuf + 8, st.st_gid); put64(statbuf + 16, st.st_size);
                if (respond(0, sizeof(statbuf)) || fwrite(statbuf, 1, sizeof(statbuf), stdout) != sizeof(statbuf) || fflush(stdout)) return -1;
                continue;
            }
            if ((st.st_mode & LKL_S_IFMT) != LKL_S_IFREG || st.st_size < 0 || (uint64_t)st.st_size > MAX_DATA_BYTES) { if (respond(-LKL_EINVAL, 0)) return -1; continue; }
            int fd = lkl_sys_open(name, LKL_O_RDONLY | LKL_O_NOFOLLOW, 0);
            if (fd < 0) { if (respond(fd, 0)) return -1; continue; }
            if (respond(0, st.st_size)) { lkl_sys_close(fd); return -1; }
            uint64_t remain = st.st_size;
            while (remain) {
                size_t amount = remain < sizeof(buffer) ? (size_t)remain : sizeof(buffer);
                ret = lkl_sys_read(fd, buffer, amount);
                if (ret <= 0 || fwrite(buffer, 1, ret, stdout) != (size_t)ret) { lkl_sys_close(fd); return -1; }
                remain -= ret;
            }
            lkl_sys_close(fd);
            if (fflush(stdout)) return -1;
            continue;
        }
        if (op == 3) {
            /* Unlink instead of truncating: stock ramdisks contain hard links. */
            ret = lkl_sys_unlink(name);
            if (ret < 0 && ret != -LKL_ENOENT) return respond(ret, 0);
            int fd = lkl_sys_open(name, LKL_O_WRONLY | LKL_O_CREAT | LKL_O_EXCL | LKL_O_NOFOLLOW, mode);
            if (fd < 0) return respond(fd, 0);
            uint64_t remain = size;
            while (remain) {
                size_t amount = remain < sizeof(buffer) ? (size_t)remain : sizeof(buffer);
                if (read_exact(buffer, amount)) { lkl_sys_close(fd); return -1; }
                size_t written = 0;
                while (written < amount) {
                    ret = lkl_sys_write(fd, buffer + written, amount - written);
                    if (ret <= 0) { lkl_sys_close(fd); return -1; }
                    written += ret;
                }
                remain -= amount;
            }
            ret = lkl_sys_fchmod(fd, mode);
            if (!ret) ret = lkl_sys_fchown(fd, 0, 0);
            if (!ret) ret = lkl_sys_fsync(fd);
            int closed = lkl_sys_close(fd);
            if (!ret) ret = closed;
        } else if (op == 4) {
            if (size) return -1;
            ret = lkl_sys_mkdir(name, mode);
            if (ret == -LKL_EEXIST) {
                struct lkl_stat st;
                ret = lkl_sys_newfstatat(LKL_AT_FDCWD, name, &st, LKL_AT_SYMLINK_NOFOLLOW);
                if (!ret && (st.st_mode & LKL_S_IFMT) != LKL_S_IFDIR) ret = -LKL_ENOTDIR;
            }
        } else if (op == 5) {
            if (!size || size > MAX_PATH_BYTES || read_exact(target, size)) return -1;
            target[size] = 0;
            if (strlen(target) != size) return -1;
            ret = lkl_sys_unlink(name);
            if (!ret || ret == -LKL_ENOENT) ret = lkl_sys_symlink(target, name);
        } else if (op == 6) {
            if (size) return -1;
            ret = lkl_sys_unlink(name);
            if (ret == -LKL_EISDIR || ret == -LKL_EPERM) ret = lkl_sys_rmdir(name);
            if (ret == -LKL_ENOENT) ret = 0;
        } else if (op == 7) {
            if (size) return -1;
            ret = lkl_sys_sync();
        } else { return respond(-LKL_ENOSYS, 0); }
        if (respond(ret, 0)) return -1;
        if (ret < 0) return -1;
    }
}

static void log_kernel(const char *message, int size) { fwrite(message, 1, size, stderr); }

#ifdef _WIN32
int wmain(int argc, wchar_t **argv) {
    if (argc != 4 || wcscmp(argv[1], L"session") || (wcscmp(argv[3], L"read") && wcscmp(argv[3], L"write"))) {
        fprintf(stderr, "usage: sinapis-apfs session IMAGE read|write\n"); return 2;
    }
    const int writable = !wcscmp(argv[3], L"write");
    struct lkl_disk disk = {0};
    _setmode(_fileno(stdin), _O_BINARY); _setmode(_fileno(stdout), _O_BINARY);
    disk.handle = CreateFileW(argv[2], GENERIC_READ | (writable ? GENERIC_WRITE : 0), 0, NULL, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, NULL);
    if (disk.handle == INVALID_HANDLE_VALUE) { fprintf(stderr, "cannot open image: %lu\n", GetLastError()); return 1; }
#else
int main(int argc, char **argv) {
    if (argc != 4 || strcmp(argv[1], "session") || (strcmp(argv[3], "read") && strcmp(argv[3], "write"))) {
        fprintf(stderr, "usage: sinapis-apfs session IMAGE read|write\n"); return 2;
    }
    const int writable = !strcmp(argv[3], "write");
    struct lkl_disk disk = {0};
    disk.fd = open(argv[2], (writable ? O_RDWR : O_RDONLY) | O_NOFOLLOW);
    if (disk.fd < 0) { perror("open image"); return 1; }
#endif
    lkl_host_ops.print = log_kernel;
    if (lkl_init(&lkl_host_ops) < 0) { fprintf(stderr, "cannot initialize filesystem worker\n"); return 1; }
    int id = lkl_disk_add(&disk);
    if (id < 0) { fprintf(stderr, "cannot attach image: %s\n", lkl_strerror(id)); return 1; }
    int ret = lkl_start_kernel("mem=128M loglevel=3");
    if (ret) { fprintf(stderr, "cannot start filesystem worker: %s\n", lkl_strerror(ret)); return 1; }
    char mountpoint[64];
    ret = lkl_mount_dev(id, 0, "apfs", writable ? 0 : LKL_MS_RDONLY, writable ? "readwrite,vol=0" : "vol=0", mountpoint, sizeof(mountpoint));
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
        int unmounted = lkl_umount_dev(id, 0, 0, 5000);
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
