#!/usr/bin/env python3
"""Apply the native virtual-USB overlay to the exact reviewed libirecovery source.

Usage: apply_libirecovery.py INPUT/libirecovery.c OUTPUT/libirecovery.c
The output retains the upstream copyright and LGPL header. No source is fetched.
"""
from pathlib import Path
import hashlib
import sys
import re

EXPECTED = 'f84bb59f027f891cd6a29af302cddb1893799f45791982cd2554363c077694e7'
source = Path(sys.argv[1]).read_bytes()
if hashlib.sha256(source).hexdigest() != EXPECTED:
    raise SystemExit('libirecovery source differs from the pinned vphone-cli 36bb0e5 file')
text = source.decode('utf-8')
def replace(before, after):
    global text
    if text.count(before) != 1:
        raise SystemExit('source anchor is missing or ambiguous: ' + before[:80])
    text = text.replace(before, after, 1)
def entry(signature, code):
    global text
    pattern = r'\s+'.join(re.escape(part) for part in signature.split()) + r'\n\{\n'
    matches = list(re.finditer(pattern, text))
    if len(matches) != 1: raise SystemExit('function anchor missing: ' + signature[:80])
    match = matches[0]
    text = text[:match.end()] + code + '\n' + text[match.end():]
replace('#include <stdio.h>', '#include "sinapis_vusb.h"\n#include <stdio.h>')
replace('struct irecv_client_private {\n', 'struct irecv_client_private {\n\tsinapis_vusb *sinapis_usb;\n\tint sinapis_owner;\n')
replace('static mutex_t listener_mutex;', 'static mutex_t listener_mutex;\nstatic mutex_t sinapis_owner_mutex;\nstatic int sinapis_owner_busy;')
replace('\tmutex_init(&listener_mutex);', '\tmutex_init(&listener_mutex);\n\tmutex_init(&sinapis_owner_mutex);')
replace('\tmutex_destroy(&listener_mutex);', '\tmutex_destroy(&listener_mutex);\n\tmutex_destroy(&sinapis_owner_mutex);')
entry('static int check_context(irecv_client_t client)', '\tif (client && client->sinapis_usb) return IRECV_E_SUCCESS;')
entry('static int irecv_get_string_descriptor_ascii(irecv_client_t client, uint8_t desc_index, unsigned char * buffer, int size)', '\tif (client && client->sinapis_usb) return sinapis_vusb_string(client->sinapis_usb, desc_index, (char*)buffer, (size_t)size, USB_TIMEOUT);')
entry('int irecv_usb_control_transfer(irecv_client_t client, uint8_t bm_request_type, uint8_t b_request, uint16_t w_value, uint16_t w_index, unsigned char *data, uint16_t w_length, unsigned int timeout)', '\tif (client && client->sinapis_usb) return sinapis_vusb_control(client->sinapis_usb, bm_request_type, b_request, w_value, w_index, data, w_length, timeout);')
entry('int irecv_usb_bulk_transfer(irecv_client_t client,\n\t\t\t\t\t\tunsigned char endpoint,\n\t\t\t\t\t\tunsigned char *data,\n\t\t\t\t\t\tint length,\n\t\t\t\t\t\tint *transferred,\n\t\t\t\t\t\tunsigned int timeout)', '\tif (client && client->sinapis_usb) return sinapis_vusb_bulk(client->sinapis_usb, endpoint, data, length, transferred, timeout);')
entry('irecv_error_t irecv_reset(irecv_client_t client)', '\tif (client && client->sinapis_usb) return sinapis_vusb_reset(client->sinapis_usb, USB_TIMEOUT) < 0 ? IRECV_E_USB_UPLOAD : IRECV_E_SUCCESS;')
entry('irecv_error_t irecv_usb_set_configuration(irecv_client_t client, int configuration)', '''\tif (client && client->sinapis_usb) {
        if (configuration < 0 || configuration > 255) return IRECV_E_INVALID_INPUT;
        int result = sinapis_vusb_control(client->sinapis_usb, 0, 9, (uint16_t)configuration, 0, NULL, 0, USB_TIMEOUT);
        if (result < 0) return IRECV_E_USB_CONFIGURATION;
        client->usb_config = configuration;
        return IRECV_E_SUCCESS;
    }''')
entry('irecv_error_t irecv_usb_set_interface(irecv_client_t client, int usb_interface, int usb_alt_interface)', '''\tif (client && client->sinapis_usb) {
        if (usb_interface < 0 || usb_interface > 255 || usb_alt_interface < 0 || usb_alt_interface > 255) return IRECV_E_INVALID_INPUT;
        /* Upstream only claims interface 0 on the host. iBSS stalls an
         * unnecessary SET_INTERFACE request for its default alternate. */
        if (usb_interface != 0 || usb_alt_interface != 0) {
            int result = sinapis_vusb_control(client->sinapis_usb, 1, 11, (uint16_t)usb_alt_interface, (uint16_t)usb_interface, NULL, 0, USB_TIMEOUT);
            if (result < 0) return IRECV_E_USB_INTERFACE;
        }
        client->usb_interface = usb_interface; client->usb_alt_interface = usb_alt_interface;
        return IRECV_E_SUCCESS;
    }''')
helper = '''
/* The explicit endpoint selects exactly one virtual device. Failure never falls
 * through to enumeration of physical Apple USB devices. */
static irecv_error_t sinapis_open_virtual(irecv_client_t *out, uint64_t ecid, const char *endpoint)
{
    if (!out || !ecid) return IRECV_E_INVALID_INPUT;
    *out = NULL;
    irecv_client_t client = calloc(1, sizeof(*client));
    if (!client) return IRECV_E_OUT_OF_MEMORY;
    mutex_lock(&sinapis_owner_mutex);
    if (sinapis_owner_busy) { mutex_unlock(&sinapis_owner_mutex); free(client); return IRECV_E_UNKNOWN_ERROR; }
    sinapis_owner_busy = 1; client->sinapis_owner = 1;
    mutex_unlock(&sinapis_owner_mutex);
    if (sinapis_vusb_open(&client->sinapis_usb, endpoint, USB_TIMEOUT) < 0) { irecv_close(client); return IRECV_E_UNABLE_TO_CONNECT; }
    unsigned char descriptor[18];
    int count = sinapis_vusb_control(client->sinapis_usb, 0x80, 6, 0x100, 0, descriptor, sizeof(descriptor), USB_TIMEOUT);
    if (count != 18 || descriptor[0] != 18 || descriptor[1] != 1 || descriptor[8] != 0xac || descriptor[9] != 5) { irecv_close(client); return IRECV_E_NO_DEVICE; }
    client->mode = (unsigned)descriptor[10] | ((unsigned)descriptor[11] << 8);
    if (client->mode != IRECV_K_DFU_MODE && client->mode != IRECV_K_PORT_DFU_MODE && client->mode != IRECV_K_RECOVERY_MODE_1 && client->mode != IRECV_K_RECOVERY_MODE_2 && client->mode != IRECV_K_RECOVERY_MODE_3 && client->mode != IRECV_K_RECOVERY_MODE_4) { irecv_close(client); return IRECV_E_UNSUPPORTED; }
    char serial[256];
    if (sinapis_vusb_string(client->sinapis_usb, descriptor[16], serial, sizeof(serial), USB_TIMEOUT) < 0) { irecv_close(client); return IRECV_E_NO_DEVICE; }
    irecv_load_device_info_from_iboot_string(client, serial);
    if (client->device_info.ecid != ecid) { irecv_close(client); return IRECV_E_NO_DEVICE; }
    if (irecv_usb_set_configuration(client, 1) != IRECV_E_SUCCESS || irecv_usb_set_interface(client, 0, 0) != IRECV_E_SUCCESS) { irecv_close(client); return IRECV_E_USB_CONFIGURATION; }
    if (client->mode > IRECV_K_RECOVERY_MODE_2 && client->mode <= IRECV_K_RECOVERY_MODE_4 && irecv_usb_set_interface(client, 1, 1) != IRECV_E_SUCCESS) { irecv_close(client); return IRECV_E_USB_INTERFACE; }
    irecv_copy_nonce_with_tag(client, "NONC", &client->device_info.ap_nonce, &client->device_info.ap_nonce_size);
    irecv_copy_nonce_with_tag(client, "SNON", &client->device_info.sep_nonce, &client->device_info.sep_nonce_size);
    *out = client;
    return IRECV_E_SUCCESS;
}

'''
replace('irecv_error_t irecv_open_with_ecid(irecv_client_t* pclient, uint64_t ecid)', helper+'irecv_error_t irecv_open_with_ecid(irecv_client_t* pclient, uint64_t ecid)')
entry('irecv_error_t irecv_open_with_ecid(irecv_client_t* pclient, uint64_t ecid)', '''    const char *virtual_endpoint = getenv("SINAPIS_VUSB_ENDPOINT");
    if (virtual_endpoint) return sinapis_open_virtual(pclient, ecid, virtual_endpoint);''')
entry('static irecv_error_t irecv_cleanup(irecv_client_t client)', '''    if (client && client->sinapis_owner) {
        sinapis_vusb_close(client->sinapis_usb); client->sinapis_usb = NULL;
        mutex_lock(&sinapis_owner_mutex); sinapis_owner_busy = 0; client->sinapis_owner = 0; mutex_unlock(&sinapis_owner_mutex);
        free(client->device_info.srnm); free(client->device_info.imei); free(client->device_info.srtg);
        free(client->device_info.serial_string); free(client->device_info.ap_nonce); free(client->device_info.sep_nonce);
        return IRECV_E_SUCCESS;
    }''')
replace('struct irecv_device_event_context {\n', 'struct irecv_device_event_context {\n    int sinapis_virtual, sinapis_stop;\n    mutex_t sinapis_guard;\n    THREAD_T sinapis_thread;\n    char *sinapis_endpoint;\n    uint64_t sinapis_ecid;\n')
replace('\t_context->callback = callback;', '\tmemset(_context, 0, sizeof(*_context));\n\t_context->callback = callback;')
events = r'''
static void sinapis_free_info(struct irecv_device_info *info) {
    free(info->srnm); free(info->imei); free(info->srtg); free(info->serial_string);
    free(info->ap_nonce); free(info->sep_nonce); memset(info, 0, sizeof(*info));
}
static void sinapis_device_event(struct irecv_device_event_context *ctx, int type, int mode, struct irecv_device_info *info) {
    irecv_device_event_t event; memset(&event, 0, sizeof(event));
    event.type = type; event.mode = mode; event.device_info = info;
    ctx->callback(&event, ctx->user_data);
}
static void *sinapis_event_loop(void *opaque) {
    struct irecv_device_event_context *ctx = opaque;
    struct irecv_device_info last; memset(&last, 0, sizeof(last)); int mode = 0;
    for (;;) {
        mutex_lock(&ctx->sinapis_guard); int stop = ctx->sinapis_stop; mutex_unlock(&ctx->sinapis_guard);
        if (stop) break;
        irecv_client_t client = NULL;
        irecv_error_t result = sinapis_open_virtual(&client, ctx->sinapis_ecid, ctx->sinapis_endpoint);
        if (result == IRECV_E_SUCCESS) {
            struct irecv_device_info current = client->device_info; memset(&client->device_info, 0, sizeof(client->device_info));
            int next_mode = (int)client->mode; irecv_close(client);
            if (mode != next_mode) {
                if (mode) {
                    /* Restore waits for removal before reconnecting. Publishing
                     * both callbacks here can replace MODE_UNKNOWN before its
                     * waiting thread reacquires the device-event mutex. Probe
                     * the new mode again on the next iteration before adding. */
                    sinapis_device_event(ctx, IRECV_DEVICE_REMOVE, mode, &last);
                    mode = 0; sinapis_free_info(&last);
                } else {
                    last = current; memset(&current, 0, sizeof(current));
                    mode = next_mode; sinapis_device_event(ctx, IRECV_DEVICE_ADD, mode, &last);
                }
            }
            sinapis_free_info(&current);
        } else if (result != IRECV_E_UNKNOWN_ERROR && mode) {
            sinapis_device_event(ctx, IRECV_DEVICE_REMOVE, mode, &last); mode = 0; sinapis_free_info(&last);
        }
        sleep(1);
    }
    sinapis_free_info(&last); return NULL;
}
static irecv_error_t sinapis_subscribe(irecv_device_event_context_t *context, irecv_device_event_cb_t callback, void *user_data) {
    const char *endpoint = getenv("SINAPIS_VUSB_ENDPOINT"); const char *value = getenv("SINAPIS_VUSB_ECID");
    if (!context || !callback || !endpoint || !value || !*value) return IRECV_E_INVALID_INPUT;
    char *end = NULL; uint64_t ecid = strtoull(value, &end, 16);
    if (!ecid || !end || *end) return IRECV_E_INVALID_INPUT;
    struct irecv_device_event_context *ctx = calloc(1, sizeof(*ctx)); if (!ctx) return IRECV_E_OUT_OF_MEMORY;
    ctx->sinapis_virtual = 1; ctx->sinapis_ecid = ecid; ctx->sinapis_endpoint = strdup(endpoint);
    if (!ctx->sinapis_endpoint) { free(ctx); return IRECV_E_OUT_OF_MEMORY; }
    ctx->callback = callback; ctx->user_data = user_data; mutex_init(&ctx->sinapis_guard);
    if (thread_new(&ctx->sinapis_thread, sinapis_event_loop, ctx) != 0) { mutex_destroy(&ctx->sinapis_guard); free(ctx->sinapis_endpoint); free(ctx); return IRECV_E_UNKNOWN_ERROR; }
    *context = ctx; return IRECV_E_SUCCESS;
}
'''
replace('irecv_error_t irecv_device_event_subscribe(irecv_device_event_context_t *context, irecv_device_event_cb_t callback, void *user_data)', events+'\nirecv_error_t irecv_device_event_subscribe(irecv_device_event_context_t *context, irecv_device_event_cb_t callback, void *user_data)')
entry('irecv_error_t irecv_device_event_subscribe(irecv_device_event_context_t *context, irecv_device_event_cb_t callback, void *user_data)', '\tif (getenv("SINAPIS_VUSB_ENDPOINT")) return sinapis_subscribe(context, callback, user_data);')
entry('irecv_error_t irecv_device_event_unsubscribe(irecv_device_event_context_t context)', '''    if (context && context->sinapis_virtual) {
        mutex_lock(&context->sinapis_guard); context->sinapis_stop = 1; mutex_unlock(&context->sinapis_guard);
        thread_join(context->sinapis_thread); thread_free(context->sinapis_thread); mutex_destroy(&context->sinapis_guard);
        free(context->sinapis_endpoint); free(context); return IRECV_E_SUCCESS;
    }''')
output=Path(sys.argv[2]);output.parent.mkdir(parents=True,exist_ok=True);output.write_text(text,encoding='utf-8')
