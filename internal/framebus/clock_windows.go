package framebus

import (
	"math/bits"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	clockDLL  = windows.NewLazySystemDLL("kernel32.dll")
	counter   = clockDLL.NewProc("QueryPerformanceCounter")
	frequency = sync.OnceValue(func() uint64 {
		var hz uint64
		if ok, _, _ := clockDLL.NewProc("QueryPerformanceFrequency").Call(uintptr(unsafe.Pointer(&hz))); ok == 0 {
			return 0
		}
		return hz
	})
)

// PublicationClockNS uses the same QPC epoch and integer scaling as
// QEMU_CLOCK_REALTIME. Multiplication can exceed 64 bits on a long-lived host.
func PublicationClockNS() uint64 {
	hz := frequency()
	var ticks uint64
	if ok, _, _ := counter.Call(uintptr(unsafe.Pointer(&ticks))); ok == 0 || hz == 0 {
		return 0
	}
	hi, lo := bits.Mul64(ticks, uint64(time.Second))
	if hi >= hz {
		return 0
	}
	ns, _ := bits.Div64(hi, lo, hz)
	return ns
}
