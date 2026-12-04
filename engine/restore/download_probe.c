/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <stdlib.h>
#include <stdio.h>
#include "download.h"
int main(int argc, char **argv) {
    if (argc != 2) return 2;
    void *data = NULL;
    size_t length = 0;
    int result = download_to_buffer(argv[1], &data, &length);
    if (result != 0) return 1;
    printf("%zu\n", length);
    free(data);
    return 0;
}
