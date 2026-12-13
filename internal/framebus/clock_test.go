//go:build linux || windows

package framebus

import (
	"testing"
	"time"
)

func TestPublicationClockNanoseconds(t *testing.T) {
	start := time.Now()
	a := PublicationClockNS()
	inner := time.Now()
	time.Sleep(60 * time.Millisecond)
	minimum := time.Since(inner)
	b := PublicationClockNS()
	maximum := time.Since(start)
	// Allow for different host clock resolutions without imposing an upper
	// bound on scheduler delay.
	delta := time.Duration(b - a)
	const tolerance = 20 * time.Millisecond
	if a == 0 || b <= a || delta < minimum-tolerance || delta > maximum+tolerance {
		t.Fatalf("publication clock %d -> %d (%s), expected %s..%s", a, b, delta, minimum, maximum)
	}
}
