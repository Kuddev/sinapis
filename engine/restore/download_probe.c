/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdlib.h>
#include <stdio.h>
#include <stdarg.h>
#include "download.h"
#include "log.h"

int main(int argc, char **argv) {
    if (argc != 2) return 2;
    /* 探针的标准输出只返回字节数，避免重试提示混入结果。正式恢复仍记录重试。 */
    log_level = LL_WARNING;
    void *data = NULL;
    size_t length = 0;
    int result = download_to_buffer(argv[1], &data, &length);
    if (result != 0) return 1;
    printf("%zu\n", length);
    free(data);
    return 0;
}
