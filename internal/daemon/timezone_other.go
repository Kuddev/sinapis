//go:build !windows

package daemon

func (*Manager) requestPhoneClock(*process) {}
