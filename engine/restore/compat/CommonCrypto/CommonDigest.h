/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_COMMON_DIGEST_H
#define SINAPIS_COMMON_DIGEST_H
#include <openssl/sha.h>
typedef unsigned long CC_LONG;
static inline unsigned char *CC_SHA256(const void *data,CC_LONG len,unsigned char *md){return SHA256(data,(size_t)len,md);}
#endif
