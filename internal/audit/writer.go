// Package audit writes a verified SHA-256 chain of daemon mutations.
package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Kuddev/sinapis/internal/filelock"
)

const RotationBytes int64 = 50_000_000

type Entry struct {
	Version        int       `json:"version"`
	Time           time.Time `json:"time"`
	Actor          string    `json:"actor"`
	Action         string    `json:"action"`
	Target         string    `json:"target,omitempty"`
	Result         string    `json:"result"`
	PreviousSHA256 string    `json:"previous_sha256"`
}

type Writer struct {
	mu       sync.Mutex
	root     string
	file     *os.File
	bytes    int64
	previous string
	part     uint64
	owner    *filelock.Lock
}

func Open(root string) (*Writer, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("audit root must be absolute")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	owner, err := filelock.Acquire(filepath.Join(root, ".lock"))
	if err != nil {
		return nil, err
	}
	opened := false
	defer func() {
		if !opened {
			owner.Close()
		}
	}()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".jsonl") && !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	w := &Writer{root: root, owner: owner}
	for _, name := range names {
		file, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return nil, err
		}
		s := bufio.NewScanner(file)
		s.Buffer(make([]byte, 4096), 1<<20)
		for s.Scan() {
			var entry Entry
			line := s.Bytes()
			if err := json.Unmarshal(line, &entry); err != nil || entry.Version != 1 || entry.PreviousSHA256 != w.previous {
				file.Close()
				return nil, errors.New("audit hash chain mismatch")
			}
			sum := sha256.Sum256(line)
			w.previous = hex.EncodeToString(sum[:])
		}
		err = s.Err()
		file.Close()
		if err != nil {
			return nil, err
		}
		var part uint64
		if _, err = fmt.Sscanf(name, "%020d.jsonl", &part); err != nil {
			return nil, err
		}
		if part > w.part {
			w.part = part
		}
	}
	if w.part == 0 {
		w.part = 1
	}
	if err := w.openPart(); err != nil {
		return nil, err
	}
	opened = true
	return w, nil
}

func (w *Writer) openPart() error {
	file, err := os.OpenFile(filepath.Join(w.root, fmt.Sprintf("%020d.jsonl", w.part)), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return err
	}
	w.file = file
	w.bytes = info.Size()
	return nil
}

func (w *Writer) Append(entry Entry) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return errors.New("audit writer closed")
	}
	entry.Version = 1
	entry.Time = time.Now().UTC()
	entry.PreviousSHA256 = w.previous
	if len(entry.Actor)+len(entry.Action)+len(entry.Target)+len(entry.Result) > 8192 {
		return errors.New("audit entry exceeds metadata limit")
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if w.bytes+int64(len(line)+1) > RotationBytes {
		if err = w.file.Close(); err != nil {
			return err
		}
		w.part++
		if err = w.openPart(); err != nil {
			return err
		}
	}
	if _, err = w.file.Write(append(line, '\n')); err != nil {
		return err
	}
	if err = w.file.Sync(); err != nil {
		return err
	}
	sum := sha256.Sum256(line)
	w.previous = hex.EncodeToString(sum[:])
	w.bytes += int64(len(line) + 1)
	return nil
}

func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := errors.Join(w.file.Close(), w.owner.Close())
	w.file = nil
	return err
}
