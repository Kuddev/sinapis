/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_COMPRESSION_H
#define SINAPIS_COMPRESSION_H
#include <stddef.h>
#include <stdint.h>
#include <lzfse.h>
#define COMPRESSION_LZFSE 0x801
static inline size_t compression_decode_buffer(uint8_t *dst,size_t dst_size,const uint8_t *src,size_t src_size,void *scratch,int algorithm) {
 if(algorithm!=COMPRESSION_LZFSE)return 0;
 return lzfse_decode_buffer(dst,dst_size,src,src_size,scratch);
}
#endif
