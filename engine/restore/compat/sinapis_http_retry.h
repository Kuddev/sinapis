/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_HTTP_RETRY_H
#define SINAPIS_HTTP_RETRY_H
#include <curl/curl.h>
#include <unistd.h>
#include "common.h"

/* Only retry retrieval operations whose caller resets the response buffer.
 * Certificate, authentication and malformed-request errors need intervention. */
static CURLcode sinapis_http_retrieve(CURL *handle, void (*reset)(void *), void *state) {
    CURLcode result = CURLE_OK;
    curl_easy_setopt(handle, CURLOPT_TIMEOUT, 20L);
    for (unsigned int attempt = 0; attempt < 3; ++attempt) {
        if (global_quit_flag) return CURLE_ABORTED_BY_CALLBACK;
        reset(state);
        result = curl_easy_perform(handle);
        long status = 0;
        curl_easy_getinfo(handle, CURLINFO_RESPONSE_CODE, &status);
        int transient_http = status == 408 || status == 429 || status == 500 ||
                             status == 502 || status == 503 || status == 504;
        int transient_network = result == CURLE_COULDNT_RESOLVE_HOST || result == CURLE_COULDNT_CONNECT ||
                                result == CURLE_OPERATION_TIMEDOUT || result == CURLE_RECV_ERROR ||
                                result == CURLE_SEND_ERROR || result == CURLE_GOT_NOTHING ||
                                result == CURLE_PARTIAL_FILE;
        if (!transient_network && !((result == CURLE_OK || result == CURLE_HTTP_RETURNED_ERROR) && transient_http)) return result;
        if (attempt == 2) return result == CURLE_OK ? CURLE_HTTP_RETURNED_ERROR : result;
        logger(LL_INFO, "Retrying current restore HTTPS request (%u/3, curl=%d, HTTP=%ld); keeping guest restore progress\n",
               attempt + 2, result, status);
        usleep(250000 * (attempt + 1));
    }
    return result;
}
#endif
