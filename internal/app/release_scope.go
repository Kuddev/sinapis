package app

// UI v3 gates macOS until native creation, display, input and reconnect have
// passed G1–G4. Provisioning availability alone does not satisfy that gate.
func releasedSystem(system string) bool { return system == "ios" }
