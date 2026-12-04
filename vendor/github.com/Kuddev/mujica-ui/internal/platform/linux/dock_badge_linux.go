//go:build linux

package linux

// SetDockBadge does nothing: the desktops Mujica runs on show a launcher icon,
// not a Dock tile with a badge, and have no labelless badge to set.
func (application *linuxApplication) SetDockBadge(text string) {}
