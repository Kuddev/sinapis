package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

type MuxUSBIdentity struct {
	Serial                                  string
	ProductID                               uint16
	OutputPacketSize                        uint16
	Input, Output, Interface, Configuration byte
}

func validBulkPacketSize(size uint16) bool {
	switch size {
	case 8, 16, 32, 64, 512, 1024:
		return true
	default:
		return false
	}
}

func usbSetup(kind, request byte, value, index, length uint16) [8]byte {
	var p [8]byte
	p[0], p[1] = kind, request
	binary.LittleEndian.PutUint16(p[2:], value)
	binary.LittleEndian.PutUint16(p[4:], index)
	binary.LittleEndian.PutUint16(p[6:], length)
	return p
}

// ConfigureMux locates the RestoreOS class-255/subclass-254/protocol-2 interface
// and configures its actual bulk endpoints. The caller must already own the
// selected VM's virtual socket; this function never enumerates host devices.
func ConfigureMux(ctx context.Context, usb *VUSB) (MuxUSBIdentity, error) {
	var identity MuxUSBIdentity
	device, err := usb.Control(ctx, usbSetup(0x80, 6, 0x100, 0, 18), nil)
	if err != nil {
		return identity, err
	}
	if len(device) != 18 || device[0] != 18 || device[1] != 1 || binary.LittleEndian.Uint16(device[8:]) != 0x5ac {
		return identity, errors.New("虚拟设备没有返回 Apple USB 描述符")
	}
	identity.ProductID = binary.LittleEndian.Uint16(device[10:])
	serial, err := usb.Control(ctx, usbSetup(0x80, 6, 0x300|uint16(device[16]), 0x409, 254), nil)
	if err != nil {
		return identity, err
	}
	if len(serial) < 2 || serial[1] != 3 || int(serial[0]) != len(serial) || len(serial)%2 != 0 {
		return identity, errors.New("客体 USB 序列号描述符无效")
	}
	units := make([]uint16, (len(serial)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(serial[2+i*2:])
	}
	// RestoreOS pads its fixed-size serial descriptor with UTF-16 NULs.
	// Only remove trailing padding; embedded control characters remain invalid.
	identity.Serial = strings.TrimRight(string(utf16.Decode(units)), "\x00")
	if identity.Serial == "" {
		return identity, errors.New("客体 USB 序列号为空")
	}
	for index := 0; index < int(device[17]); index++ {
		header, err := usb.Control(ctx, usbSetup(0x80, 6, 0x200|uint16(index), 0, 9), nil)
		if err != nil {
			return identity, err
		}
		if len(header) != 9 || header[0] != 9 || header[1] != 2 {
			return identity, errors.New("客体 USB 配置头无效")
		}
		length := binary.LittleEndian.Uint16(header[2:])
		if length < 9 || length > 16<<10 {
			return identity, errors.New("客体 USB 配置描述符超限")
		}
		config, err := usb.Control(ctx, usbSetup(0x80, 6, 0x200|uint16(index), 0, length), nil)
		if err != nil {
			return identity, err
		}
		if len(config) != int(length) {
			return identity, errors.New("客体 USB 配置描述符不完整")
		}
		active := false
		candidate := identity
		candidate.Configuration = config[5]
		for offset := 0; offset < len(config); {
			if offset+2 > len(config) {
				return identity, errors.New("USB 描述符截断")
			}
			size, kind := int(config[offset]), config[offset+1]
			if size < 2 || offset+size > len(config) {
				return identity, errors.New("USB 描述符长度无效")
			}
			entry := config[offset : offset+size]
			if kind == 4 {
				active = size >= 9 && entry[3] == 0 && entry[4] == 2 && entry[5] == 255 && entry[6] == 254 && entry[7] == 2
				if active {
					candidate.Interface = entry[2]
					candidate.Input, candidate.Output = 0, 0
					candidate.OutputPacketSize = 0
				}
			} else if kind == 5 && active && size >= 7 && entry[3]&3 == 2 {
				if entry[2]&0x80 != 0 {
					candidate.Input = entry[2]
				} else {
					candidate.Output = entry[2]
					candidate.OutputPacketSize = binary.LittleEndian.Uint16(entry[4:])
					if !validBulkPacketSize(candidate.OutputPacketSize) {
						return identity, errors.New("客体 USB mux 输出端点包大小无效")
					}
				}
				if candidate.Input&15 != 0 && candidate.Output&15 != 0 {
					current, err := usb.Control(ctx, usbSetup(0x80, 8, 0, 0, 1), nil)
					if err != nil {
						return identity, err
					}
					if len(current) != 1 {
						return identity, errors.New("客体 USB 当前配置响应无效")
					}
					// Reapplying an active configuration tears down its endpoints;
					// Apple's virtual controller cannot perform that teardown.
					if current[0] != candidate.Configuration {
						if _, err := usb.Control(ctx, usbSetup(0, 9, uint16(candidate.Configuration), 0, 0), nil); err != nil {
							return identity, err
						}
					}
					// SET_CONFIGURATION activates alternate 0. Claiming its
					// interface is host-only; Apple's virtual controller does
					// not implement an extra SET_INTERFACE for that alternate.
					return candidate, nil
				}
			}
			offset += size
		}
	}
	return identity, errors.New("客体 USB 描述符没有 RestoreOS mux 接口")
}
