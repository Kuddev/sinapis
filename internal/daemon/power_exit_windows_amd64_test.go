//go:build windows && amd64

package daemon

import (
	"io"
	"os"
	"os/exec"
	"testing"
)

func TestEnginePolicyShutdownHelperProcess(t *testing.T) {
	if os.Getenv("SINAPIS_POLICY_SHUTDOWN_CHILD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
}

func TestEnginePolicyShutdownReleasesEntriesAndHandles(t *testing.T) {
	t.Setenv("SINAPIS_ENGINE_LOCALITY", "auto")

	var pids []int
	defer func() {
		for _, pid := range pids {
			releaseEnginePolicyController(pid)
		}
	}()

	for i := 0; i < 4; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestEnginePolicyShutdownHelperProcess$")
		cmd.Env = append(os.Environ(), "SINAPIS_POLICY_SHUTDOWN_CHILD=1", "GORACE=atexit_sleep_ms=0")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatalf("stdin pipe: %v", err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		release, err := bindProcessOwner(cmd)
		if err != nil {
			_ = stdin.Close()
			_ = cmd.Wait()
			t.Fatalf("bindProcessOwner: %v", err)
		}
		proc := cmd.Process
		pids = append(pids, proc.Pid)
		setIOSLocality(proc)
		setEngineBackgroundPolicy(proc, true)
		setEngineBackgroundPolicy(proc, false)
		setEngineHighLoadPolicy(proc, true)
		setEngineHighLoadPolicy(proc, false)

		_ = stdin.Close()
		waitErr := cmd.Wait()
		release()
		// A detached call after exit/release must not repopulate state or leak handles.
		setIOSLocality(proc)
		setEnginePowerPolicy(proc, true)
		if waitErr != nil {
			t.Fatalf("wait child: %v", waitErr)
		}
	}

	retained, handles := 0, 0
	for _, pid := range pids {
		enginePoliciesMu.Lock()
		entry := enginePolicies[uint32(pid)]
		enginePoliciesMu.Unlock()
		if entry != nil {
			retained++
		}
		if lease := lookupIOSLocality(pid); lease != nil {
			lease.mu.Lock()
			if lease.handle != 0 {
				handles++
			}
			lease.mu.Unlock()
		}
	}
	if retained != 0 || handles != 0 {
		t.Fatalf("exited=%d retained=%d retained_handles=%d: engine policy state survived child exit and job release", len(pids), retained, handles)
	}
}
