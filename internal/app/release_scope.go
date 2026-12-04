package app

// UI v3 gates macOS until native creation, display, input and reconnect have
// passed G1–G4. Provisioning availability alone does not satisfy that gate.
func releasedSystem(system string) bool { return system == "ios" }

func (m *Model) environmentState() string {
	if !m.state.Environment.Checked {
		return "unknown"
	}
	warning := false
	for _, check := range m.state.Environment.Checks {
		switch check.State {
		case "ok", "available":
		case "warning", "warn", "unsupported":
			warning = true
		default:
			return "failed"
		}
	}
	if warning {
		return "paused"
	}
	return "running"
}
