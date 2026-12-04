#!/usr/bin/env python3
"""Verify that the test host's Vulkan loader can enumerate its CPU driver."""
import argparse
import ctypes as c
import json
import os
from pathlib import Path
import sys


class InstanceInfo(c.Structure):
    _fields_ = [('type', c.c_uint32), ('next', c.c_void_p), ('flags', c.c_uint32),
                ('application', c.c_void_p), ('layer_count', c.c_uint32),
                ('layers', c.POINTER(c.c_char_p)), ('extension_count', c.c_uint32),
                ('extensions', c.POINTER(c.c_char_p))]


def check(code, operation):
    if code != 0:
        raise RuntimeError(f'{operation} failed with VkResult {code}')


def probe(library):
    library.vkCreateInstance.argtypes = [c.POINTER(InstanceInfo), c.c_void_p, c.POINTER(c.c_void_p)]
    library.vkCreateInstance.restype = c.c_int32
    library.vkEnumeratePhysicalDevices.argtypes = [c.c_void_p, c.POINTER(c.c_uint32), c.POINTER(c.c_void_p)]
    library.vkEnumeratePhysicalDevices.restype = c.c_int32
    library.vkGetPhysicalDeviceProperties.argtypes = [c.c_void_p, c.c_void_p]
    library.vkGetPhysicalDeviceProperties.restype = None
    library.vkDestroyInstance.argtypes = [c.c_void_p, c.c_void_p]
    library.vkDestroyInstance.restype = None
    instance = c.c_void_p()
    check(library.vkCreateInstance(c.byref(InstanceInfo(type=1)), None, c.byref(instance)), 'vkCreateInstance')
    try:
        count = c.c_uint32()
        check(library.vkEnumeratePhysicalDevices(instance, c.byref(count), None), 'vkEnumeratePhysicalDevices')
        if not 0 < count.value <= 64:
            raise RuntimeError(f'Unexpected Vulkan device count: {count.value}')
        devices = (c.c_void_p * count.value)()
        check(library.vkEnumeratePhysicalDevices(instance, c.byref(count), devices), 'vkEnumeratePhysicalDevices')
        results = []
        for device in devices[:count.value]:
            # VkPhysicalDeviceProperties has a fixed ABI; reserve aligned space
            # for its limits/sparse fields and read the leading identity fields.
            properties = (c.c_uint64 * 512)()
            library.vkGetPhysicalDeviceProperties(device, properties)
            fields = c.cast(properties, c.POINTER(c.c_uint32))
            name = c.string_at(c.addressof(properties) + 20, 256).split(b'\0', 1)[0].decode('utf-8')
            results.append({'name': name, 'api_version': fields[0], 'driver_version': fields[1],
                            'vendor_id': fields[2], 'device_type': fields[4]})
        if not any(d['device_type'] == 4 and 'llvmpipe' in d['name'].lower() for d in results):
            raise RuntimeError(f'The pinned Mesa CPU test driver is missing: {results}')
        return {'schema': 1, 'platform': sys.platform, 'passed': True, 'devices': results}
    finally:
        library.vkDestroyInstance(instance, None)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--loader', required=True)
    parser.add_argument('--out', type=Path, required=True)
    args = parser.parse_args()
    args.out.unlink(missing_ok=True)
    if os.name == 'nt':
        with os.add_dll_directory(str(Path(args.loader).resolve().parent)):
            result = probe(c.CDLL(args.loader))
    else:
        result = probe(c.CDLL(args.loader))
    args.out.write_text(json.dumps(result, indent=2) + '\n', encoding='utf-8')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
