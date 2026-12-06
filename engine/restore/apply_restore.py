#!/usr/bin/env python3
"""Create a portable standalone copy of pinned MobileRestoreCore sources."""
from pathlib import Path
import hashlib,json,re,sys
root=Path(__file__).resolve().parent
src=Path(sys.argv[1]);out=Path(sys.argv[2]);out.mkdir(parents=True,exist_ok=True)
manifest=json.loads((root/'sources.json').read_text(encoding='utf-8'))
for item in manifest['files']:
 if not item['path'].startswith('restore/'):continue
 relative=Path(item['path']).relative_to('restore');source=src/relative
 data=source.read_bytes()
 if hashlib.sha256(data).hexdigest()!=item['sha256']:raise SystemExit('restore source hash mismatch: '+str(relative))
 target=out/relative;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(data)
p=out/'Bridge/vphone_restore_bridge.c';s=p.read_text(encoding='utf-8')
start=s.index('    g_line_len = 0;\n    fake_stdout = funopen(')
end=s.index('\n    /*',start)
s=s[:start]+'''    /* Standalone helper: the owner captures stdout/stderr as process streams.
     * Keep structured logging/progress callbacks; no Darwin FILE* swapping. */
'''+s[end:]
start=s.index('    if (fake_stdout) {',s.index('\ndone:'))
end=s.index('\n    set_update_progress_func',start)
s=s[:start]+s[end:]
p.write_text(s,encoding='utf-8')
# Expose upstream's existing FLAG_NO_RESTORE through the standalone bridge so
# the same native transport can boot an SSH ramdisk without rewriting disks.
p=out/'Include/vphone_restore_bridge.h'
s=p.read_text(encoding='utf-8')
s=s.replace('    bool erase;', '    bool erase;\n    /* Boot the selected restore ramdisk, then stop before restoring storage. */\n    bool no_restore;', 1)
p.write_text(s,encoding='utf-8')
p=out/'Bridge/vphone_restore_bridge.c'
s=p.read_text(encoding='utf-8')
s=s.replace('    if (options->shsh_only) {', '    if (options->no_restore) {\n        flags |= FLAG_NO_RESTORE;\n    }\n    if (options->shsh_only) {', 1)
p.write_text(s,encoding='utf-8')
# A ramdisk boot uploads the recovery components without reading the system
# image. Keep checking every other component and retain the full restore gate.
p=out/'Core/idevicerestore.c'
s=p.read_text(encoding='utf-8')
signature='build_identity_check_components_in_ipsw(plist_t build_identity, ipsw_archive_t ipsw)'
if s.count(signature)!=2:raise SystemExit('restore component checker signature changed')
s=s.replace(signature,
            'build_identity_check_components_in_ipsw(plist_t build_identity, ipsw_archive_t ipsw, int flags)')
s=s.replace('build_identity_check_components_in_ipsw(build_identity, client->ipsw)',
            'build_identity_check_components_in_ipsw(build_identity, client->ipsw, client->flags)')
start=s.index('int build_identity_check_components_in_ipsw(', s.index('int build_identity_check_components_in_ipsw(')+1)
check=s[start:]
check=check.replace('if (key && node) {',
                    'if (key && node && !((flags & FLAG_NO_RESTORE) && strcmp(key, "OS") == 0)) {', 1)
s=s[:start]+check
s=s.replace('if (needs_os_extraction && !(client->flags & FLAG_SHSHONLY)) {',
            'if (needs_os_extraction && !(client->flags & (FLAG_SHSHONLY | FLAG_NO_RESTORE))) {')
p.write_text(s,encoding='utf-8')
p=out/'config.h';s=p.read_text(encoding='utf-8');s=s.replace('#define _DARWIN_BETTER_REALPATH 1','')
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
p.write_text(s,encoding='utf-8')

# DFU 切换先清理客户端，再注册传输进度；Windows 的临界区必须在首次加锁前初始化。
# 三个入口共享上游 thread_once，既支持提前清理，也保留并发回调的初始化顺序。
p=out/'Core/common.c'
s=p.read_text(encoding='utf-8')
for signature in ['uint32_t progress_get_next_tag(void)',
                  'void finalize_progress(uint32_t tag)',
                  'void set_progress(uint32_t tag, double progress)']:
 before=signature+'\n{\n\tmutex_lock(&prog_mutex);'
 if s.count(before)!=1:raise SystemExit('restore progress entry changed: '+signature)
 s=s.replace(before,signature+'\n{\n\tthread_once(&progress_info_once, _init_progress_info);\n\tmutex_lock(&prog_mutex);',1)
p.write_text(s,encoding='utf-8')

# FILE* 会预读缓冲；直接移动底层描述符会留下旧缓冲，导致 ASR 读取错误区间。
p=out/'Transfer/ipsw.c'
s=p.read_text(encoding='utf-8')
before='\t\tfstat(fileno(handle->file), &st);\n\t\thandle->size = st.st_size;'
if s.count(before)!=1:raise SystemExit('restore image stat site changed')
s=s.replace(before,'''\t\tif (fstat(fileno(handle->file), &st) != 0 || st.st_size < 0) {
\t\t\tlogger(LL_ERROR, "Cannot determine filesystem image size: %s\\n", strerror(errno));
\t\t\tfclose(handle->file);
\t\t\tfree(handle);
\t\t\treturn NULL;
\t\t}
\t\thandle->size = st.st_size;''',1)
before='''\t\tif (whence == SEEK_SET) {
\t\t\trewind(handle->file);
\t\t}
\t\treturn (_lseeki64(fileno(handle->file), offset, whence) < 0) ? -1 : 0;'''
if s.count(before)!=1:raise SystemExit('restore image seek site changed')
s=s.replace(before,'\t\treturn _fseeki64(handle->file, offset, whence);',1)
before='\t\treturn _lseeki64(fileno(handle->file), 0, SEEK_CUR);'
if s.count(before)!=1:raise SystemExit('restore image tell site changed')
s=s.replace(before,'\t\treturn _ftelli64(handle->file);',1)
p.write_text(s,encoding='utf-8')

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
# Restore downloads must retain libcurl's peer/host verification. The standalone
# helper does not inherit the upstream developer tool's insecure TLS setting.
for relative in ['Transfer/download.c', 'Transfer/restore.c']:
 p=out/relative
 s=p.read_text(encoding='utf-8')
 s=s.replace('/* disable SSL verification to allow download from untrusted https locations */', '/* Verify the downloaded component source. */')
 # 便携包没有 MSYS2 的 ca-bundle.crt；使用宿主证书库，同时保留证书和主机名校验。
 s=s.replace('curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 0);', '''curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 1L);
\tcurl_easy_setopt(handle, CURLOPT_SSL_VERIFYHOST, 2L);
#ifdef _WIN32
\tcurl_easy_setopt(handle, CURLOPT_SSL_OPTIONS, (long)CURLSSLOPT_NATIVE_CA);
#endif
\tcurl_easy_setopt(handle, CURLOPT_CONNECTTIMEOUT, 15L);
\tcurl_easy_setopt(handle, CURLOPT_TIMEOUT, 60L);''')
 if relative=='Transfer/download.c':
  s=s.replace('CURLOPT_XFERINFOFUNCTION, (curl_progress_callback)&download_progress', 'CURLOPT_XFERINFOFUNCTION, (curl_xferinfo_callback)&download_progress')
  s=s.replace('double p = ((double)dlnow / (double)dltotal);', 'double p = dltotal > 0 ? ((double)dlnow / (double)dltotal) : 0.0;')
  s=s.replace('curl_easy_perform(handle);', 'curl_easy_setopt(handle, CURLOPT_FAILONERROR, 1L);\n\tCURLcode transfer_result = curl_easy_perform(handle);')
  s=s.replace('if (response.length > 0) {', 'if (transfer_result == CURLE_OK && response.length > 0) {')
  s=s.replace('} else {\n\t\tres = -1;\n\t}', '} else {\n\t\tfree(response.content);\n\t\tres = -1;\n\t}')
  s=s.replace('if ((sz == 0) ||', 'if (transfer_result != CURLE_OK || (sz == 0) ||')
  s=s.replace('#include "common.h"', '#include "common.h"\n#include "sinapis_http_retry.h"', 1)
  marker='int download_to_buffer(const char* url, void** buf, size_t* length)'
  if s.count(marker)!=1:raise SystemExit('download buffer entry changed')
  s=s.replace(marker,'''static void sinapis_download_reset(void *opaque)
{
    curl_response *response = opaque;
    response->length = 0;
    response->content[0] = '\\0';
}

'''+marker,1)
  # 只对内存中的小资源请求重试；失败响应清空，避免把两次正文拼接后交给客体。
  s=s.replace('CURLcode transfer_result = curl_easy_perform(handle);',
              'CURLcode transfer_result = sinapis_http_retrieve(handle, sinapis_download_reset, &response);',1)
 else:
  # 将 TLS/网络失败停在来源请求处，避免给客体伪造已完成的空响应，最后只剩 ASR 超时。
  if s.count('curl_easy_perform(handle);')!=2:raise SystemExit('restore HTTP request sites changed')
  s=s.replace('char curl_error_message[CURL_ERROR_SIZE];', 'char curl_error_message[CURL_ERROR_SIZE] = {0};')
  s=s.replace('curl_easy_perform(handle);', 'CURLcode transfer_result = curl_easy_perform(handle);')
  before='\tcurl_easy_cleanup(handle);\n\n\tplist_t dict = plist_new_dict();'
  if s.count(before)!=2:raise SystemExit('restore HTTP cleanup sites changed')
  s=s.replace(before,'''\tcurl_easy_cleanup(handle);
\tif (transfer_result != CURLE_OK) {
\t\tlogger(LL_ERROR, "Restore HTTPS request failed (%d): %s\\n", transfer_result,
\t\t       curl_error_message[0] ? curl_error_message : curl_easy_strerror(transfer_result));
\t\tplist_free(response_headers);
\t\tfree(response->content);
\t\tfree(response);
\t\treturn -1;
\t}

\tplist_t dict = plist_new_dict();''')
  s=s.replace('#include "common.h"', '#include "common.h"\n#include "sinapis_http_retry.h"',1)
  marker='int restore_send_url_asset(struct idevicerestore_client_t* client, plist_t message)'
  if s.count(marker)!=1:raise SystemExit('restore URL asset entry changed')
  s=s.replace(marker,'''typedef struct {
    CURL *handle;
    query_response *response;
    plist_t *headers;
} sinapis_restore_http_state;

static void sinapis_restore_http_reset(void *opaque)
{
    sinapis_restore_http_state *state = opaque;
    state->response->length = 0;
    state->response->content[0] = '\\0';
    plist_free(*state->headers);
    *state->headers = plist_new_dict();
    curl_easy_setopt(state->handle, CURLOPT_HEADERDATA, *state->headers);
}

'''+marker,1)
  s=s.replace('CURLcode transfer_result = curl_easy_perform(handle);', '''sinapis_restore_http_state request_state = { handle, response, &response_headers };
    CURLcode transfer_result = sinapis_http_retrieve(handle, sinapis_restore_http_reset, &request_state);''')
  # 这两处 POST 都是取解密材料；保留原请求正文和 headers，重试不重复写入客体磁盘。
  s=s.replace('curl_slist_append(header, header_tmp);', 'header = curl_slist_append(header, header_tmp);',1)
 p.write_text(s,encoding='utf-8')

# Device re-enumeration and RestoreOS boot take longer under TCG than hardware.
# Scale only upstream device-event waits; socket and HTTP deadlines stay bounded.
for relative, expected in [('Core/idevicerestore.c', 8), ('Recovery/dfu.c', 4), ('Recovery/recovery.c', 1)]:
 p=out/relative
 s=p.read_text(encoding='utf-8')
 s=s.replace('#include "idevicerestore.h"', '#include "idevicerestore.h"\n#include "sinapis_timeout.h"', 1)
 s,count=re.subn(r'(cond_wait_timeout\(&client->device_event_cond, &client->device_event_mutex, )(\d+)(\))',
  r'\1sinapis_restore_timeout_ms(\2)\3',s)
 if count!=expected:raise SystemExit('restore timeout sites changed: '+relative)
 p.write_text(s,encoding='utf-8')
