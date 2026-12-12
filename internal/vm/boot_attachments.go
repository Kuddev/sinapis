package vm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

const BootManifestFile = "sinapis-boot.json"

// Keep restore-specific IPSW data opaque in the storage layer. Only names
// derived from hex digests may be linked from the source directory.
type bootAttachments struct {
	Profile      GuestProfileID       `json:"profile"`
	Product      string               `json:"product"`
	Version      string               `json:"version"`
	Build        string               `json:"build"`
	Agent        agentproto.Bootstrap `json:"agent"`
	Code         string               `json:"code"`
	CodeSHA256   string               `json:"code_sha256"`
	Vars         string               `json:"vars"`
	Disk         string               `json:"disk"`
	Base         DiskBase             `json:"base"`
	BaseSize     int64                `json:"base_bytes"`
	BaseModified int64                `json:"base_modified_ns"`
	RootFS       json.RawMessage      `json:"rootfs"`
	Files        []json.RawMessage    `json:"files"`
}

func readBootAttachments(dir string, base DiskBase) (*bootAttachments, string, error) {
	data, err := regularRead(filepath.Join(dir, BootManifestFile), 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var b bootAttachments
	if json.Unmarshal(data, &b) != nil || b.Profile != MacOSARM64 || b.Code != ARM64EFIFirmware || b.Vars != ARM64EFIVars ||
		b.Disk != overlayName || b.Base != base || len(b.Files) == 0 || len(b.Files) > 64 || b.Agent.ValidateVSock(b.Agent.CID) != nil {
		return nil, "", errors.New("invalid macOS boot manifest or agent binding")
	}
	st, err := os.Lstat(filepath.Join(dir, base.Name))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0222 != 0 || st.Size() != b.BaseSize || st.ModTime().UnixNano() != b.BaseModified {
		return nil, "", errors.New("macOS boot manifest base changed")
	}
	return &b, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// AgentBootstrap also supports standalone UEFI packages without restore receipts.
func (s Spec) AgentBootstrap() (agentproto.Bootstrap, error) {
	var empty agentproto.Bootstrap
	if s.NativeGuestID() != MacOSARM64 {
		return empty, errors.New("agent v1 requires a macOS profile")
	}
	base, err := FindDiskBase(s.Directory)
	if err != nil {
		return empty, err
	}
	b, _, err := readBootAttachments(s.Directory, base)
	if err != nil {
		return empty, err
	}
	a := agentproto.VSockBootstrap(s.CID)
	if b != nil {
		a = b.Agent
	}
	return a, a.ValidateVSock(s.CID)
}

func (b *bootAttachments) clone(ctx context.Context, src, stage string, cid uint32, links *[]string) error {
	if cid != 0 {
		b.Agent = agentproto.VSockBootstrap(cid)
	}
	if err := b.Agent.ValidateVSock(b.Agent.CID); err != nil {
		return err
	}
	if _, digest, err := hashFile(ctx, filepath.Join(stage, b.Code)); err != nil || digest != b.CodeSHA256 {
		return errors.Join(err, errors.New("UEFI CODE digest mismatch"))
	}
	for _, record := range b.Files {
		var file struct {
			File, SHA256 string
			Bytes        int64
		}
		if json.Unmarshal(record, &file) != nil || !strings.HasSuffix(file.File, ".payload") || len(file.File) != 64+len(".payload") || file.Bytes <= 0 || len(file.SHA256) != 64 {
			return errors.New("invalid boot payload record")
		}
		if _, err := hex.DecodeString(file.File[:64]); err != nil {
			return err
		}
		name := filepath.Join(src, file.File)
		st, err := os.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0222 != 0 || st.Size() != file.Bytes {
			return errors.New("boot payload must be read-only and match its declared size")
		}
		if err := LinkBootPayload(stage, name, st); err != nil {
			return err
		}
		*links = append(*links, file.File)
		if n, digest, err := hashFile(ctx, filepath.Join(stage, file.File)); err != nil || n != file.Bytes || digest != file.SHA256 {
			return errors.Join(err, errors.New("boot payload digest mismatch"))
		}
	}
	base, err := FindDiskBase(stage)
	if err != nil {
		return err
	}
	st, err := os.Stat(filepath.Join(stage, base.Name))
	if err != nil {
		return err
	}
	b.Base, b.BaseSize, b.BaseModified = base, st.Size(), st.ModTime().UnixNano()
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(stage, BootManifestFile), data)
}
