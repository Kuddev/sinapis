//go:build windows

package daemon

import (
	"os"
	"os/exec"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestRestrictedEngineToken(t *testing.T) {
	if os.Getenv("SINAPIS_RESTRICTED_HELPER") == "1" {
		var token windows.Token
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
			t.Fatal(err)
		}
		defer token.Close()
		groups, err := token.GetTokenGroups()
		if err != nil {
			t.Fatal(err)
		}
		for _, group := range groups.AllGroups() {
			if group.Sid.String() == "S-1-5-32-544" && group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
				t.Fatal("administrators group still grants access")
			}
		}
		var size uint32
		windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &size)
		if size == 0 || size > 64<<10 {
			t.Fatal("invalid privilege data size")
		}
		data := make([]byte, size)
		if err = windows.GetTokenInformation(token, windows.TokenPrivileges, &data[0], size, &size); err != nil {
			t.Fatal(err)
		}
		privileges := (*windows.Tokenprivileges)(unsafe.Pointer(&data[0]))
		name, _ := windows.UTF16PtrFromString("SeChangeNotifyPrivilege")
		var notify windows.LUID
		if err = windows.LookupPrivilegeValue(nil, name, &notify); err != nil {
			t.Fatal(err)
		}
		for _, privilege := range privileges.AllPrivileges() {
			if privilege.Luid != notify {
				t.Fatal("engine retained a privileged capability", privilege.Luid)
			}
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
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("restrictEngine must suppress console window creation: %+v", cmd.SysProcAttr)
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restricted engine launch: %v\n%s", err, output)
	}
}
