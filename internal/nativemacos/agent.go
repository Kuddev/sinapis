package nativemacos

import (
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Kuddev/sinapis/internal/agentproto"
	"github.com/Kuddev/sinapis/internal/vm"
)

const agentExecutable = "/usr/local/libexec/sinapis-agent"
const agentDaemon = "/Library/LaunchDaemons/org.sinapis.agent.plist"

// AgentInjection describes a root:wheel install on the Data volume. The
// executable can live in the shared image. The CID-specific plist belongs
// to the device's private layer. No guest path is supplied by the archive.
type AgentInjection struct {
	Bootstrap    agentproto.Bootstrap `json:"bootstrap"`
	Executable   AgentFile            `json:"executable"`
	LaunchDaemon AgentFile            `json:"launch_daemon"`
	Plist        string               `json:"plist"`
}

type AgentFile struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode"`
	UID  uint32 `json:"uid"`
	GID  uint32 `json:"gid"`
	ImagePin
}

func LaunchDaemonPlist(cid uint32, b agentproto.Bootstrap) (string, error) {
	if err := b.ValidateVSock(cid); err != nil {
		return "", err
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>org.sinapis.agent</string>
<key>ProgramArguments</key><array>
<string>%s</string>
<string>--vsock-cid</string><string>%d</string>
<string>--vsock-port</string><string>%d</string>
<string>--exchange</string><string>/private/var/db/sinapis/exchange</string>
<string>--allow-shutdown</string>
</array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ThrottleInterval</key><integer>10</integer>
<key>Umask</key><integer>63</integer>
</dict></plist>
`, agentExecutable, b.CID, b.Port), nil
}

// PlanAgentInjection verifies the local release pin before parsing Mach-O.
// It opens the supplied image and executable read-only and never mounts them.
func PlanAgentInjection(ctx context.Context, s vm.Spec, executable string, pin ImagePin) (AgentInjection, error) {
	var zero AgentInjection
	if !filepath.IsAbs(executable) || !pin.valid() || pin.Bytes > 128<<20 {
		return zero, errors.New("invalid sinapis-agent executable pin")
	}
	b, err := s.AgentBootstrap()
	if err != nil {
		return zero, err
	}
	plist, err := LaunchDaemonPlist(s.CID, b)
	if err != nil {
		return zero, err
	}
	f, st, err := openRegular(executable)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	if st.Size() != pin.Bytes {
		return zero, errors.New("agent length mismatch")
	}
	h := sha256.New()
	if err := copyContext(ctx, h, f, pin.Bytes); err != nil {
		return zero, err
	}
	if !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), pin.SHA256) {
		return zero, errors.New("agent SHA-256 mismatch")
	}
	m, err := macho.NewFile(f)
	if err != nil || m.Magic != macho.Magic64 || m.Cpu != macho.CpuArm64 || m.Type != macho.TypeExec {
		return zero, errors.New("agent requires a darwin/arm64 executable")
	}
	mac := false
	for _, cmd := range m.Loads {
		raw := cmd.Raw()
		if len(raw) < 8 {
			continue
		}
		switch binary.LittleEndian.Uint32(raw) {
		case 0x32: // LC_BUILD_VERSION, PLATFORM_MACOS
			if len(raw) < 24 || binary.LittleEndian.Uint32(raw[8:]) != 1 {
				return zero, errors.New("agent platform is not macOS")
			}
			mac = true
		case 0x24: // LC_VERSION_MIN_MACOSX
			mac = len(raw) >= 16
		}
	}
	now, err := f.Stat()
	if err != nil || !mac || now.Size() != st.Size() || !now.ModTime().Equal(st.ModTime()) {
		return zero, errors.New("invalid or changed macOS agent")
	}
	return AgentInjection{Bootstrap: b, Executable: AgentFile{Path: agentExecutable, Mode: 0555, ImagePin: pin},
		LaunchDaemon: AgentFile{Path: agentDaemon, Mode: 0444, ImagePin: ImagePin{Bytes: int64(len(plist)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(plist)))}}, Plist: plist}, ctx.Err()
}
