#ifndef MUJICA_FILEWATCH_DARWIN_H
#define MUJICA_FILEWATCH_DARWIN_H

#include <stdint.h>

typedef struct mujica_fsevents mujica_fsevents;

// mujica_fsevents_open starts an FSEvents stream on path; every event is reported
// through mujicaFileEvent with handle. It returns NULL when the stream cannot start.
mujica_fsevents *mujica_fsevents_open(const char *path, uintptr_t handle);

// mujica_fsevents_close stops the stream and returns only after no callback is
// running or will run.
void mujica_fsevents_close(mujica_fsevents *stream);

#endif
