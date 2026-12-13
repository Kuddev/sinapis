package guest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The iPhoneOS binary from build 49067877106 includes the patched icli libraries.
const (
	SinapisVphonedSHA256 = "552330e858414b09361ba9f5089a9c258e5182fbb767288aa1fdd591ee58514d"
	SinapisVphonedSize   = 10848368
	agentStagingPath     = "/var/root/Library/Caches/vphoned.next"
)

type AgentRuntime struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Instance string `json:"instance"`
	IOS      string `json:"ios"`
	API      int    `json:"api_version"`
	Hash     string `json:"binary_hash"`
	Device   struct {
		Version string `json:"ios_version"`
		Product string `json:"product_type"`
	} `json:"sinapis_device"`
}

func (c *Client) agentRuntime(ctx context.Context) (AgentRuntime, error) {
	var h AgentRuntime
	raw, err := c.Health(ctx)
	if err != nil {
		return h, err
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return h, err
	}
	if h.Name != "vphoned" || h.Status != "ok" || h.Instance == "" || h.API != 1 || h.IOS != "26.6.2" {
		return h, errors.New("客体未确认 iOS 26.6.2 和 vphoned API v1")
	}
	return h, nil
}

func (h AgentRuntime) verify() error {
	if h.Hash == Vphoned2171SHA256 {
		return errors.New("客体仍在运行原版 vphoned 2.17.1，检查是否加载了升级前的快照")
	}
	if h.Hash != SinapisVphonedSHA256 {
		return fmt.Errorf("客体 vphoned 与签名包 SHA-256 不一致，预期 %s", SinapisVphonedSHA256)
	}
	if h.Device.Version != h.IOS || h.Device.Product == "" {
		return errors.New("新版代理未确认 iOS 版本和设备型号")
	}
	return nil
}

// VerifySinapisAgent checks the resident process, including after a loadvm.
func (c *Client) VerifySinapisAgent(ctx context.Context) (AgentRuntime, error) {
	h, err := c.agentRuntime(ctx)
	if err != nil {
		return h, err
	}
	return h, h.verify()
}

// UpdateSinapisAgent uses vphoned's own verified cache and launchd restart.
// The installed system executable remains the boot fallback. No arbitrary
// guest paths or executable hashes are accepted.
func (c *Client) UpdateSinapisAgent(ctx context.Context, image []byte) (AgentRuntime, error) {
	sum := sha256.Sum256(image)
	if len(image) != SinapisVphonedSize || hex.EncodeToString(sum[:]) != SinapisVphonedSHA256 {
		return AgentRuntime{}, errors.New("vphoned 文件长度或 SHA-256 与已发布的 iOS ARM64 版本不符")
	}
	return c.applyAgent(ctx, image)
}

func (c *Client) applyAgent(ctx context.Context, image []byte) (AgentRuntime, error) {
	old, err := c.agentRuntime(ctx)
	if err != nil {
		return old, err
	}
	if old.Hash != Vphoned2171SHA256 {
		return old, old.verify()
	}
	if err := c.Upload(ctx, agentStagingPath, bytes.NewReader(image), int64(len(image))); err != nil {
		return old, err
	}
	current, err := c.agentRuntime(ctx)
	if err != nil {
		return current, err
	}
	if current.Instance != old.Instance || current.Hash != old.Hash {
		return current, errors.New("上传期间客体服务已切换，未提交更新")
	}
	raw, applyErr := c.RPC(ctx, "agent.apply_update", map[string]string{"sha256": SinapisVphonedSHA256})
	var rejected *RPCRejection
	if errors.As(applyErr, &rejected) {
		return old, applyErr
	}
	var receipt struct{ Restarting bool }
	if applyErr == nil && (json.Unmarshal(raw, &receipt) != nil || !receipt.Restarting) {
		return old, errors.New("客体未确认重启代理")
	}
	// A restart can close the stream before the apply reply arrives. Only
	// read health from here on. Never retry the mutation on a lost reply.
	wait, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	var last error
	for {
		select {
		case <-wait.Done():
			return old, fmt.Errorf("未确认新版客体服务：%w", errors.Join(wait.Err(), applyErr, last))
		case <-timer.C:
		}
		probe, stop := context.WithTimeout(wait, 5*time.Second)
		current, last = c.agentRuntime(probe)
		stop()
		if last == nil && current.Instance != old.Instance {
			return current, current.verify()
		}
		timer.Reset(time.Second)
	}
}
