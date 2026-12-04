#!/usr/bin/env python3
"""Create a portable standalone copy of pinned MobileRestoreCore sources."""
from pathlib import Path
import hashlib,json,sys
root=Path(__file__).resolve().parent
src=Path(sys.argv[1]);out=Path(sys.argv[2]);out.mkdir(parents=True,exist_ok=True)
manifest=json.loads((root/'sources.json').read_text())
for item in manifest['files']:
 if not item['path'].startswith('restore/'):continue
 relative=Path(item['path']).relative_to('restore');source=src/relative
 data=source.read_bytes()
 if hashlib.sha256(data).hexdigest()!=item['sha256']:raise SystemExit('restore source hash mismatch: '+str(relative))
 target=out/relative;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(data)
p=out/'Bridge/vphone_restore_bridge.c';s=p.read_text()
start=s.index('    g_line_len = 0;\n    fake_stdout = funopen(')
end=s.index('\n    /*',start)
s=s[:start]+'''    /* Standalone helper: the owner captures stdout/stderr as process streams.
     * Keep structured logging/progress callbacks; no Darwin FILE* swapping. */
'''+s[end:]
start=s.index('    if (fake_stdout) {',s.index('\ndone:'))
end=s.index('\n    set_update_progress_func',start)
s=s[:start]+s[end:]
p.write_text(s)
p=out/'config.h';s=p.read_text();s=s.replace('#define _DARWIN_BETTER_REALPATH 1','')
s+='''
#ifdef _WIN32
#undef HAVE_STRSEP
#undef HAVE_REALPATH
#undef HAVE_LOCALTIME_R
#undef HAVE_DLFCN_H
#define WIN32 1
#define __MINGW_USE_VC2005_COMPAT 1
#endif
'''
p.write_text(s)

# Darwin's nanosecond clock is not available on Linux or Windows. The restore
# transfer rate limiter requires a monotonic source in all three environments.
p=out/'Transfer/asr.c'
s=p.read_text(encoding='utf-8')
s=s.replace('clock_gettime_nsec_np(CLOCK_MONOTONIC)', 'sinapis_monotonic_ns()')
s=s.replace('#include "asr.h"', '#include "asr.h"\n#include "sinapis_clock.h"')
p.write_text(s,encoding='utf-8')

# This module controls macOS launchd's physical-USB claimant. It has no
# equivalent role for a Windows/Linux virtual USB transport.
p=out/'Core/deviceinterfaced.c'
s=p.read_text(encoding='utf-8')
start=s.index('#include <errno.h>')
s=s[:start]+'#ifdef __APPLE__\n'+s[start:]+'''
#else
#include <errno.h>
#include "deviceinterfaced.h"
int deviceinterfaced_control_start(void) { errno = ENOTSUP; return -1; }
void deviceinterfaced_control_stop(void) {}
#endif
'''
p.write_text(s,encoding='utf-8')
p=out/'Transfer/asr.c'
s=p.read_text(encoding='utf-8')
s=s.replace('#include <poll.h>', '#include "sinapis_poll.h"')
s=s.replace('struct pollfd pfd = { .fd = fd, .events = POLLOUT, .revents = 0 };\n\t\tpoll(&pfd, 1, 100);', 'sinapis_wait_writable(fd);')
p.write_text(s,encoding='utf-8')
