/* SPDX-License-Identifier: LGPL-2.1-or-later */
#ifndef SINAPIS_POLL_H
#define SINAPIS_POLL_H
#ifdef _WIN32
#include <winsock2.h>
#include <stdint.h>
static inline void sinapis_wait_writable(int fd) {
    WSAPOLLFD pfd = { (SOCKET)(uintptr_t)(unsigned int)fd, POLLWRNORM, 0 };
    WSAPoll(&pfd, 1, 100);
}
#else
#include <poll.h>
static inline void sinapis_wait_writable(int fd) {
    struct pollfd pfd = { fd, POLLOUT, 0 };
    poll(&pfd, 1, 100);
}
#endif
#endif
