"""Bind TSS HTTPS to the independently pinned Apple PKI root certificate."""
import hashlib
import json
from pathlib import Path
import ssl
import urllib.request


def prepare_tss(source, work):
    pin = json.loads(Path(__file__).with_name('tss-trust.json').read_text(encoding='utf-8'))
    certificate = work / 'AppleIncRootCertificate.cer'
    if not certificate.exists():
        with urllib.request.urlopen(pin['url'], timeout=30) as response:
            data = response.read(65537)
        if len(data) > 65536 or hashlib.sha256(data).hexdigest() != pin['sha256']:
            raise SystemExit('Apple TSS root certificate digest mismatch')
        certificate.write_bytes(data)
    data = certificate.read_bytes()
    if hashlib.sha256(data).hexdigest() != pin['sha256']:
        raise SystemExit('Apple TSS root certificate digest mismatch')
    pem = ssl.DER_cert_to_PEM_cert(data)
    tss = source / 'src/tss.c'
    text = tss.read_text(encoding='utf-8')
    if 'static const char sinapis_tss_root[]' not in text:
        text = text.replace('#include "libtatsu/tss.h"',
            '#include "libtatsu/tss.h"\n\n'
            '/* Apple PKI root, DER SHA-256: ' + pin['sha256'] + ' */\n'
            'static const char sinapis_tss_root[] = ' + json.dumps(pem) + ';', 1)
        text = text.replace('/* disable SSL verification to allow download from untrusted https locations */',
            '/* Sinapis requires authenticated HTTPS ticket requests. */')
        text = text.replace('curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 0);',
            'curl_easy_setopt(handle, CURLOPT_SSL_VERIFYPEER, 1L);\n'
            '\t\tcurl_easy_setopt(handle, CURLOPT_SSL_VERIFYHOST, 2L);')
        text = text.replace('curl_easy_setopt(handle, CURLOPT_ERRORBUFFER, curl_error_message);',
            'struct curl_blob root = {(void*)sinapis_tss_root, sizeof(sinapis_tss_root) - 1, CURL_BLOB_COPY};\n'
            '\t\tif (curl_easy_setopt(handle, CURLOPT_CAINFO_BLOB, &root) != CURLE_OK) {\n'
            '\t\t\terror("TSS HTTPS backend does not support the pinned Apple root\\n");\n'
            '\t\t\tcurl_slist_free_all(header);\n'
            '\t\t\tcurl_easy_cleanup(handle);\n'
            '\t\t\tbreak;\n'
            '\t\t}\n'
            '\t\tcurl_easy_setopt(handle, CURLOPT_CONNECTTIMEOUT, 15L);\n'
            '\t\tcurl_easy_setopt(handle, CURLOPT_TIMEOUT, 60L);\n'
            '\t\tcurl_easy_setopt(handle, CURLOPT_FAILONERROR, 1L);\n'
            '\t\tcurl_easy_setopt(handle, CURLOPT_ERRORBUFFER, curl_error_message);', 1)
        text = text.replace('curl_easy_perform(handle);',
            'CURLcode transfer_result = curl_easy_perform(handle);', 1)
        text = text.replace('\n\t\tif (strstr(response->content, "MESSAGE=SUCCESS")) {',
            '\n\t\tif (transfer_result == CURLE_PEER_FAILED_VERIFICATION || '
            'transfer_result == CURLE_SSL_CACERT_BADFILE) {\n'
            '\t\t\terror("TSS certificate verification failed: %s\\n", curl_error_message);\n'
            '\t\t\tbreak;\n'
            '\t\t}\n'
            '\t\tif (transfer_result != CURLE_OK) {\n'
            '\t\t\terror("TSS transfer failed: %s\\n", curl_error_message);\n'
            '\t\t\tstatus_code = -1;\n'
            '\t\t\tbreak;\n'
            '\t\t}\n'
            '\n\t\tif (transfer_result == CURLE_OK && strstr(response->content, "MESSAGE=SUCCESS")) {', 1)
        # libtatsu otherwise hides certificate and server errors in normal runs.
        begin = text.index('static void error(')
        end = text.index('static void debug(', begin)
        text = text[:begin] + text[begin:end].replace(
            '        if (debug_level < 1)\n                return;\n', '') + text[end:]
        text = text.replace('"http://gs.apple.com', '"https://gs.apple.com')
        tss.write_text(text, encoding='utf-8')
    # Cached dependency builds must also change when the source overlay changes.
    overlay = hashlib.sha256(Path(__file__).read_bytes()).hexdigest()
    return 'apple-tss-root-v2-' + pin['sha256'] + '-' + overlay
