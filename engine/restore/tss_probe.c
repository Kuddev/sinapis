/* SPDX-License-Identifier: LGPL-2.1-or-later */
#include <plist/plist.h>
#include <libtatsu/tss.h>
int main(int argc, char **argv) {
    if (argc != 2) return 2;
    plist_t request = plist_new_dict();
    plist_t response = tss_request_send(request, argv[1]);
    plist_free(request);
    if (!response) return 1;
    plist_free(response);
    return 0;
}
