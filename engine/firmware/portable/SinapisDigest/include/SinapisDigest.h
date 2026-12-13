#ifndef SINAPIS_DIGEST_H
#define SINAPIS_DIGEST_H
#include <stddef.h>
#include <stdint.h>
int sinapis_sha256(const uint8_t *input, size_t size, uint8_t output[32]);
#endif
