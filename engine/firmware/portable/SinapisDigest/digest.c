#include "SinapisDigest.h"
#include <openssl/evp.h>

int sinapis_sha256(const uint8_t *input, size_t size, uint8_t output[32]) {
    unsigned int written = 0;
    return EVP_Digest(input, size, output, &written, EVP_sha256(), NULL) == 1 && written == 32;
}
