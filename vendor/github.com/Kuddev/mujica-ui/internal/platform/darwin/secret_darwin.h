#ifndef MUJICA_SECRET_DARWIN_H
#define MUJICA_SECRET_DARWIN_H

#include <stddef.h>

/* Each call returns an OSStatus: 0 for success. mujica_secret_load allocates *data
 * with malloc; the caller frees it. */
int mujica_secret_store(const char *service, const char *account, const unsigned char *data, size_t length);
int mujica_secret_load(const char *service, const char *account, unsigned char **data, size_t *length);
int mujica_secret_delete(const char *service, const char *account);

#endif
