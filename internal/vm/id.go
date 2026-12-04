package vm

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"sync"
	"time"
)

var validID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var legacyID = regexp.MustCompile(`^[0-9a-f]{32}$`)
var idClock struct {
	sync.Mutex
	milliseconds int64
	sequence     uint16
}

// NewID returns a canonical UUIDv7. Timestamp and sequence are monotonic within
// this process; the remaining 62 random bits separate independent processes.
func NewID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	idClock.Lock()
	ms := time.Now().UnixMilli()
	if ms < 0 || ms >= 1<<48 {
		idClock.Unlock()
		return "", errors.New("UUIDv7 timestamp out of range")
	}
	if ms > idClock.milliseconds {
		idClock.milliseconds = ms
		idClock.sequence = uint16(raw[6]&15)<<8 | uint16(raw[7])
	} else {
		ms = idClock.milliseconds
		idClock.sequence++
		if idClock.sequence >= 1<<12 {
			ms++
			idClock.milliseconds = ms
			idClock.sequence = 0
		}
	}
	seq := idClock.sequence
	idClock.Unlock()
	for i := 5; i >= 0; i-- {
		raw[i] = byte(ms)
		ms >>= 8
	}
	raw[6] = 0x70 | byte(seq>>8)
	raw[7] = byte(seq)
	raw[8] = (raw[8] & 0x3f) | 0x80
	var encoded [32]byte
	hex.Encode(encoded[:], raw[:])
	return string(encoded[:8]) + "-" + string(encoded[8:12]) + "-" + string(encoded[12:16]) + "-" + string(encoded[16:20]) + "-" + string(encoded[20:]), nil
}
func ValidID(id string) bool { return validID.MatchString(id) }
