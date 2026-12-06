#!/usr/bin/env python3
"""Enumerate the pinned CI driver or hardware suitable for Apple-PV imports."""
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


class Extension(c.Structure):
    _fields_ = [('name', c.c_char * 256), ('version', c.c_uint32)]


class QueueProperties(c.Structure):
    _fields_ = [('flags', c.c_uint32), ('count', c.c_uint32),
                ('timestamp_bits', c.c_uint32), ('granularity', c.c_uint32 * 3)]


def check(code, operation):
    if code != 0:
        raise RuntimeError(f'{operation} failed with VkResult {code}')


def probe(library, driver='mesa-ci'):
    library.vkCreateInstance.argtypes = [c.POINTER(InstanceInfo), c.c_void_p, c.POINTER(c.c_void_p)]
    library.vkCreateInstance.restype = c.c_int32
    library.vkEnumeratePhysicalDevices.argtypes = [c.c_void_p, c.POINTER(c.c_uint32), c.POINTER(c.c_void_p)]
    library.vkEnumeratePhysicalDevices.restype = c.c_int32
    library.vkGetPhysicalDeviceProperties.argtypes = [c.c_void_p, c.c_void_p]
    library.vkGetPhysicalDeviceProperties.restype = None
    library.vkDestroyInstance.argtypes = [c.c_void_p, c.c_void_p]
    library.vkDestroyInstance.restype = None
    library.vkEnumerateDeviceExtensionProperties.argtypes = [c.c_void_p, c.c_char_p,
                                                             c.POINTER(c.c_uint32), c.POINTER(Extension)]
    library.vkEnumerateDeviceExtensionProperties.restype = c.c_int32
    library.vkGetPhysicalDeviceQueueFamilyProperties.argtypes = [c.c_void_p, c.POINTER(c.c_uint32),
                                                                c.POINTER(QueueProperties)]
    library.vkGetPhysicalDeviceQueueFamilyProperties.restype = None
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
            n = c.c_uint32()
            check(library.vkEnumerateDeviceExtensionProperties(device, None, c.byref(n), None),
                  'vkEnumerateDeviceExtensionProperties')
            if n.value > 8192:
                raise RuntimeError(f'Unexpected extension count: {n.value}')
            extensions = (Extension * n.value)()
            check(library.vkEnumerateDeviceExtensionProperties(device, None, c.byref(n), extensions),
                  'vkEnumerateDeviceExtensionProperties')
            host_import = any(e.name == b'VK_EXT_external_memory_host' for e in extensions[:n.value])
            library.vkGetPhysicalDeviceQueueFamilyProperties(device, c.byref(n), None)
            if not 0 < n.value <= 256:
                raise RuntimeError(f'Unexpected queue family count: {n.value}')
            queues = (QueueProperties * n.value)()
            library.vkGetPhysicalDeviceQueueFamilyProperties(device, c.byref(n), queues)
            combined = [i for i, queue in enumerate(queues[:n.value]) if queue.count and queue.flags & 3 == 3]
            results.append({'name': name, 'api_version': fields[0], 'driver_version': fields[1],
                            'vendor_id': fields[2], 'device_id': fields[3], 'device_type': fields[4],
                            'external_memory_host': host_import, 'graphics_compute_families': combined,
                            'hardware_candidate': fields[4] in (1, 2) and host_import and bool(combined)})
        if driver == 'mesa-ci' and not any(d['device_type'] == 4 and 'llvmpipe' in d['name'].lower() for d in results):
            raise RuntimeError(f'The pinned Mesa CPU test driver is missing: {results}')
        if driver == 'hardware' and not any(d['hardware_candidate'] for d in results):
            raise RuntimeError(f'No hardware GPU supports host-memory imports and graphics/compute queues: {results}')
        # 枚举能力只证明候选设备存在；实际选卡、内存导入与客体帧必须由运行引擎验收。
        return {'schema': 1, 'platform': sys.platform, 'driver_requirement': driver,
                'passed': True, 'devices': results, 'renderer_selected_device_verified': False,
                'guest_frame_verified': False}
    finally:
        library.vkDestroyInstance(instance, None)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--loader', required=True)
    parser.add_argument('--out', type=Path, required=True)
    parser.add_argument('--driver', choices=['mesa-ci', 'hardware'], default='mesa-ci')
    args = parser.parse_args()
    args.out.unlink(missing_ok=True)
    if os.name == 'nt':
        with os.add_dll_directory(str(Path(args.loader).resolve().parent)):
            result = probe(c.CDLL(args.loader), args.driver)
    else:
        result = probe(c.CDLL(args.loader), args.driver)
    args.out.write_text(json.dumps(result, indent=2) + '\n', encoding='utf-8')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
