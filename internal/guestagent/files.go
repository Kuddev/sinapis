package guestagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Kuddev/sinapis/internal/guest"
)

const maxBlock = 256 << 10
const maxFile = 8 << 30

type session struct {
	root        *os.Root
	hooks       Hooks
	transfers   map[string]*transfer
	used        map[string]bool
	captureName string
	picture     []byte
}
type transfer struct {
	name, stage  string
	file         *os.File
	reader       io.Reader
	size, offset int64
	sum          hash.Hash
	writing      bool
	last         time.Time
}
type request struct {
	Transfer, Path string
	Offset         *int64
	Data           []byte
	SHA256         string
}
type response struct {
	Offset int64  `json:"offset"`
	Data   []byte `json:"data,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

func (s *session) drop(id string) {
	t := s.transfers[id]
	if t == nil {
		return
	}
	if t.file != nil {
		t.file.Close()
	}
	if t.stage != "" {
		s.root.Remove(t.stage)
	}
	delete(s.transfers, id)
}
func (s *session) close() {
	for id := range s.transfers {
		s.drop(id)
	}
}
func (s *session) expire() {
	for id, t := range s.transfers {
		if time.Since(t.last) > time.Minute {
			s.drop(id)
		}
	}
}

func (s *session) capture(shot guest.Screenshot, limit int) ([]byte, error) {
	if shot.Bytes != len(shot.Data) || shot.Bytes < 1 || shot.Bytes > 32<<20 || shot.Width < 1 || shot.Height < 1 || max(shot.Width, shot.Height) > limit ||
		(shot.MIMEType != "image/png" && shot.MIMEType != "image/jpeg") {
		return nil, errors.New("invalid capture")
	}
	if shot.Bytes <= 512<<10 {
		return json.Marshal(shot)
	}
	for _, pending := range s.transfers {
		if pending.file == nil {
			return nil, errors.New("capture already in progress")
		}
	}
	if s.root == nil || s.picture != nil {
		return nil, errors.New("capture requires an available file channel")
	}
	s.picture = shot.Data
	s.captureName = "captures/" + rand.Text()
	shot.Data = nil
	return json.Marshal(struct {
		guest.Screenshot
		Path string `json:"path"`
	}{shot, s.captureName})
}

func validPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 4096 || strings.ContainsAny(name, "\\:\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

func (s *session) begin(name string, writing bool) (*transfer, error) {
	t := &transfer{name: name, writing: writing, sum: sha256.New()}
	if strings.SplitN(name, "/", 2)[0] == "captures" {
		if writing || name != s.captureName || s.picture == nil {
			return nil, invalid
		}
		t.reader = bytes.NewReader(s.picture)
		t.size = int64(len(s.picture))
		s.picture = nil
		s.captureName = ""
		return t, nil
	}
	// Root confines lookups even if a directory changes between checks.
	if writing {
		if _, err := s.root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("exchange destination exists or is unavailable")
		}
		if parent := path.Dir(name); parent != "." {
			if err := s.root.MkdirAll(parent, 0700); err != nil {
				return nil, invalid
			}
		}
		t.stage = ".upload-" + rand.Text()
		f, err := s.root.OpenFile(t.stage, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return nil, errors.New("cannot stage upload")
		}
		t.file = f
	} else {
		st, err := s.root.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxFile {
			return nil, invalid
		}
		f, err := s.root.Open(name)
		if err != nil {
			return nil, invalid
		}
		after, err := f.Stat()
		if err != nil || !os.SameFile(st, after) || st.Size() != after.Size() {
			f.Close()
			return nil, invalid
		}
		t.file, t.reader, t.size = f, f, st.Size()
	}
	return t, nil
}

func (s *session) block(ctx context.Context, writing bool, data []byte) (payload []byte, err error) {
	var b request
	if !decode(data, &b) || b.Transfer == "" || len(b.Transfer) > 128 || b.Offset == nil || *b.Offset < 0 || !validPath(b.Path) || len(b.Data) > maxBlock {
		return nil, invalid
	}
	id := b.Transfer
	t := s.transfers[id]
	if t == nil {
		if *b.Offset != 0 || len(s.transfers) >= 8 || s.used[id] || len(s.used) >= 4096 {
			return nil, invalid
		}
		t, err = s.begin(b.Path, writing)
		if err != nil {
			return nil, err
		}
		if s.used == nil {
			s.used = make(map[string]bool)
		}
		s.used[id] = true
		s.transfers[id] = t
	}
	finished := false
	defer func() {
		if err != nil || finished {
			s.drop(id)
		}
	}()
	if t.name != b.Path || t.writing != writing || t.offset != *b.Offset {
		return nil, invalid
	}
	t.last = time.Now()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if writing {
		if len(b.Data) != 0 {
			if b.SHA256 != "" || t.offset+int64(len(b.Data)) > maxFile {
				return nil, invalid
			}
			if _, err := t.file.Write(b.Data); err != nil {
				return nil, errors.New("exchange write failed")
			}
			t.sum.Write(b.Data)
			t.offset += int64(len(b.Data))
			return json.Marshal(response{Offset: t.offset})
		}
		if b.SHA256 != hex.EncodeToString(t.sum.Sum(nil)) {
			return nil, errors.New("upload digest mismatch")
		}
		if err := errors.Join(t.file.Sync(), t.file.Close(), ctx.Err()); err != nil {
			return nil, errors.New("upload not committed")
		}
		t.file = nil
		if err := s.root.Link(t.stage, t.name); err != nil {
			return nil, errors.New("upload destination unavailable")
		}
		finished = true
		return json.Marshal(response{Offset: t.offset, SHA256: b.SHA256})
	}
	if len(b.Data) != 0 || b.SHA256 != "" {
		return nil, invalid
	}
	if t.offset == t.size {
		finished = true
		return json.Marshal(response{Offset: t.offset, SHA256: hex.EncodeToString(t.sum.Sum(nil))})
	}
	buf := make([]byte, min(maxBlock, t.size-t.offset))
	if _, err := io.ReadFull(t.reader, buf); err != nil {
		return nil, errors.New("exchange file truncated")
	}
	t.sum.Write(buf)
	t.offset += int64(len(buf))
	return json.Marshal(response{Offset: *b.Offset, Data: buf})
}
