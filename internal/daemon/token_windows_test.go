//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestRestrictedEngineToken(t *testing.T) {
	if os.Getenv("SINAPIS_RESTRICTED_HELPER") == "1" {
		var token windows.Token
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
			t.Fatal(err)
		}
		defer token.Close()
		result, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("IsTokenRestricted").Call(uintptr(token))
		if result == 0 {
			t.Fatal("engine token was not restricted")
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestRestrictedEngineToken$")
	cmd.Env = append(os.Environ(), "SINAPIS_RESTRICTED_HELPER=1")
	release, err := restrictEngine(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restricted engine launch: %v\n%s", err, output)
	}
}
