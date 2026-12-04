package scheduler

import (
	"testing"
	"time"
)

func TestAdmissionReservesHeadroomAndForceIsExplicit(t *testing.T) {
	a := Admission{Available: func() (uint64, error) { return 8 << 30, nil }}
	release, err := a.Reserve("one", 6<<30, Foreground, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.Reserve("two", 1<<30, Background, false); err == nil {
		t.Fatal("overcommitted pending launches")
	}
	release()
	release()
	release, err = a.Reserve("two", 7<<30, Background, true)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if _, err = a.Reserve("bad", 1, "unknown", false); err == nil {
		t.Fatal("unknown priority accepted")
	}
}
func TestPressureMustPersistForTenSeconds(t *testing.T) {
	a := Admission{}
	start := time.Unix(1000, 0)
	if a.BackgroundPauseRequired(start, 91, 100) || a.BackgroundPauseRequired(start.Add(9*time.Second), 99, 100) {
		t.Fatal("paused too early")
	}
	if !a.BackgroundPauseRequired(start.Add(10*time.Second), 91, 100) {
		t.Fatal("sustained pressure ignored")
	}
	if a.BackgroundPauseRequired(start.Add(11*time.Second), 90, 100) {
		t.Fatal("threshold is not strict")
	}
	if a.BackgroundPauseRequired(start.Add(12*time.Second), 99, 100) {
		t.Fatal("pressure interval did not reset")
	}
}
