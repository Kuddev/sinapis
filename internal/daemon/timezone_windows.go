package daemon

import (
	"context"
	"encoding/json"
	"time"
	"unsafe"

	"github.com/Kuddev/sinapis/internal/guest"
	"golang.org/x/sys/windows"
)

// Windows 时区名随语言变化。使用系统 ICU 映射注册表键名，保留夏令时规则。
func windowsTimeZoneID() string {
	var info struct {
		windows.Timezoneinformation
		KeyName    [128]uint16
		DisableDST byte
	}
	read := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetDynamicTimeZoneInformation")
	convert := windows.NewLazySystemDLL("icu.dll").NewProc("ucal_getTimeZoneIDForWindowsID")
	if read.Find() != nil || convert.Find() != nil {
		return ""
	}
	status, _, _ := read.Call(uintptr(unsafe.Pointer(&info)))
	if uint32(status) == 0xffffffff || info.KeyName[0] == 0 {
		return ""
	}
	var output [128]uint16
	var code int32
	n, _, _ := convert.Call(uintptr(unsafe.Pointer(&info.KeyName[0])), ^uintptr(0), 0,
		uintptr(unsafe.Pointer(&output[0])), uintptr(len(output)), uintptr(unsafe.Pointer(&code)))
	if code > 0 || n == 0 || n >= uintptr(len(output)) {
		return ""
	}
	return windows.UTF16ToString(output[:n])
}

// 调用方持有 Manager.mu。每个运行代次只保留一个延迟校时/时区同步任务，
// 将非必要校时工作移出首触关键路径，并在暂停、进程替换或关机时立即取消。
func (m *Manager) requestPhoneClockForGeneration(p *process, gen uint64, genCtx context.Context, deferDelay time.Duration) {
	if p == nil || p.channels == nil || genCtx == nil {
		return
	}
	go m.runPhoneClockForGeneration(p, gen, genCtx, deferDelay)
}

func (m *Manager) runPhoneClockForGeneration(p *process, gen uint64, genCtx context.Context, deferDelay time.Duration) {
	ctx, cancel := context.WithCancel(genCtx)
	defer cancel()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	// 单独的传输连接避免首次触屏等待后台校时完成。
	client := iosProbeClient(p.channels.dialGuest)
	defer client.Close()
	active := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return ctx.Err() == nil && m.canProbe(p) && p.generation == gen && p.record.GuestReady && p.record.State == "running"
	}
	if deferDelay > 0 {
		timer := time.NewTimer(deferDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	var next *time.Timer
	defer func() {
		if next != nil {
			next.Stop()
		}
	}()
	for {
		if !active() {
			return
		}
		// iOS 启动后 timed 可能用上次关机时间覆盖 RTC。把宿主时间交给
		// timed 校准，保留客体手动设定。周期复查也覆盖宿主睡眠和改时区。
		probe, stop := context.WithTimeout(ctx, 10*time.Second)
		_, _ = client.RPC(probe, "time.clock", map[string]float64{"time": float64(time.Now().UnixMicro()) / 1e6})
		stop()
		// 前一笔 RPC 期间可能发生暂停、替换或关机，不能跨代次继续发请求。
		if !active() {
			return
		}
		syncGuestZone(ctx, client, active)
		if !active() {
			return
		}
		if next == nil {
			next = time.NewTimer(time.Minute)
		} else {
			next.Reset(time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-next.C:
		}
	}
}

func syncGuestZone(parent context.Context, client *guest.Client, active func() bool) {
	id := windowsTimeZoneID()
	if id == "" || !active() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	// 先只读探测，兼容尚未实现 time.timezone 的旧代理。相同时保持原设置。
	data, err := client.RPC(ctx, "time.timezone", map[string]string{})
	var current struct {
		ID     string `json:"identifier"`
		Offset *int   `json:"seconds_from_gmt"`
	}
	if err != nil || json.Unmarshal(data, &current) != nil || current.ID == "" || current.Offset == nil || current.ID == id {
		return
	}
	if active() {
		_, _ = client.RPC(ctx, "time.timezone", map[string]string{"identifier": id})
	}
}
