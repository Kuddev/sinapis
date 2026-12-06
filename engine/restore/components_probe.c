/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <plist/plist.h>
#include "idevicerestore.h"
#include "common.h"
#include "dfu.h"
#include "recovery.h"
#include "ipsw.h"

int build_identity_check_components_in_ipsw(plist_t, ipsw_archive_t, int);

static void component(plist_t manifest, const char *key, const char *path) {
    plist_t entry = plist_new_dict();
    plist_t info = plist_new_dict();
    plist_dict_set_item(info, "Path", plist_new_string(path));
    plist_dict_set_item(entry, "Info", info);
    plist_dict_set_item(manifest, key, entry);
}

static int large_file(ipsw_archive_t archive) {
    const uint64_t size = (UINT64_C(5) << 30) + 19;
    uint64_t measured = 0;
    if (ipsw_get_file_size(archive, "System.dmg", &measured) != 0 || measured != size) return 1;
    ipsw_file_handle_t file = ipsw_file_open(archive, "System.dmg");
    if (!file) return 1;
    char data[4];
    /* 先触发预读，再跨越 4 GiB 边界并相对移动，验证 FILE 缓冲与逻辑位置一致。 */
    int ok = ipsw_file_size(file) == size &&
        ipsw_file_read(file, data, 2) == 2 && memcmp(data, "HE", 2) == 0 &&
        ipsw_file_tell(file) == 2 &&
        ipsw_file_seek(file, -4, SEEK_END) == 0 &&
        ipsw_file_read(file, data, 1) == 1 && data[0] == 'T' &&
        ipsw_file_tell(file) == (int64_t)size - 3 &&
        ipsw_file_seek(file, 1, SEEK_CUR) == 0 &&
        ipsw_file_read(file, data, 2) == 2 && memcmp(data, "IL", 2) == 0 &&
        ipsw_file_seek(file, 0, SEEK_SET) == 0 &&
        ipsw_file_read(file, data, 4) == 4 && memcmp(data, "HEAD", 4) == 0;
    ipsw_file_close(file);
    return ok ? 0 : 1;
}

int main(int argc, char **argv) {
    if (argc == 2) {
        /* 每个入口在独立进程中首先执行，覆盖首次注册之前的清理和回调。 */
        struct idevicerestore_client_t client = {0};
        if (strcmp(argv[1], "progress-cleanup") == 0) {
            dfu_client_free(&client);
            recovery_client_free(&client);
        } else if (strcmp(argv[1], "progress-update") == 0) {
            set_progress(1, 0.5);
        } else if (strcmp(argv[1], "progress-tag") == 0) {
            if (progress_get_next_tag() != 2) return 1;
        } else {
            return 2;
        }
        register_progress(7, "transfer");
        set_progress(7, 0.5);
        finalize_progress(7);
        finalize_progress(7);
        return 0;
    }
    if (argc != 3) return 2;
    int flags = strcmp(argv[2], "ramdisk") == 0 ? FLAG_NO_RESTORE : 0;
    if (strcmp(argv[2], "ticket") == 0) flags = FLAG_SHSHONLY;
    ipsw_archive_t archive = ipsw_open(argv[1]);
    if (!archive) return 2;
    if (strcmp(argv[2], "large-file") == 0) {
        int result = large_file(archive);
        ipsw_close(archive);
        return result;
    }
    plist_t identity = plist_new_dict();
    plist_t manifest = plist_new_dict();
    component(manifest, "OS", "System.dmg");
    component(manifest, "RestoreKernelCache", "kernelcache");
    component(manifest, "RestoreRamDisk", "ramdisk.dmg");
    component(manifest, "RestoreDeviceTree", "devicetree");
    plist_dict_set_item(identity, "Manifest", manifest);
    int result = build_identity_check_components_in_ipsw(identity, archive, flags);
    plist_free(identity);
    ipsw_close(archive);
    return result == 0 ? 0 : 1;
}
