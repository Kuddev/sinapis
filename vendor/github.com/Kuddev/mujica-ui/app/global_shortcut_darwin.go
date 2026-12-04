package app

import darwinplatform "github.com/Kuddev/mujica-ui/internal/platform/darwin"

func nativeRegisterGlobalShortcut(s GlobalShortcut, pressed func()) (func(), error) {
	return darwinplatform.RegisterGlobalShortcut(s.Modifiers, s.Key, pressed)
}
