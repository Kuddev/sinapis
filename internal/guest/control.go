package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

// Control is a VM-bound channel. The owner handles readiness and shutdown.
type Control interface {
	Version(context.Context) (SystemVersion, error)
	Resolution(context.Context) (Resolution, error)
	LaunchApp(context.Context, string) (int64, error)
	Screenshot(context.Context, int) (Screenshot, error)
	Upload(context.Context, string, io.Reader, int64) error
	Download(context.Context, string, io.Writer, int64) error
}

var _ Control = (*AgentClient)(nil)
var _ Control = VphonedControl{}

// Screenshot accepts inline images and single-use exchange files for images
// larger than one agent envelope. Verify the image before exposing its bytes.
func (c *AgentClient) Screenshot(ctx context.Context, maxDimension int) (Screenshot, error) {
	if maxDimension < 1 || maxDimension > 4096 {
		return Screenshot{}, errors.New("截图最大边长须为 1–4096")
	}
	var reply struct {
		Screenshot
		Path string `json:"path"`
	}
	if err := c.request(ctx, "display.screenshot", map[string]int{"max_dimension": maxDimension}, &reply); err != nil {
		return Screenshot{}, err
	}
	shot := reply.Screenshot
	if shot.Width < 1 || shot.Height < 1 || max(shot.Width, shot.Height) > maxDimension || shot.Bytes < 1 || shot.Bytes > 32<<20 {
		return Screenshot{}, errors.New("客体截图尺寸或大小无效")
	}
	if reply.Path != "" {
		if len(shot.Data) != 0 || !strings.HasPrefix(reply.Path, "captures/") {
			return Screenshot{}, errors.New("客体截图文件引用无效")
		}
		var buf bytes.Buffer
		if err := c.Download(ctx, reply.Path, &buf, int64(shot.Bytes)); err != nil {
			return Screenshot{}, err
		}
		shot.Data = buf.Bytes()
	}
	if len(shot.Data) != shot.Bytes {
		return Screenshot{}, errors.New("客体截图长度不符")
	}
	cfg, decode := png.DecodeConfig, png.Decode
	switch shot.MIMEType {
	case "image/jpeg":
		cfg, decode = jpeg.DecodeConfig, jpeg.Decode
	case "image/png":
	default:
		return Screenshot{}, errors.New("不支持的截图格式")
	}
	info, err := cfg(bytes.NewReader(shot.Data))
	if err != nil || info.Width != shot.Width || info.Height != shot.Height {
		return Screenshot{}, errors.New("客体截图尺寸不符")
	}
	if _, err := decode(bytes.NewReader(shot.Data)); err != nil {
		return Screenshot{}, err
	}
	return shot, ctx.Err()
}

// VphonedControl keeps legacy method names and exchange paths out of agent v1.
type VphonedControl struct{ *Client }

func (c VphonedControl) Version(ctx context.Context) (SystemVersion, error) {
	data, err := c.AppDeviceInfo(ctx)
	if err != nil {
		return SystemVersion{}, err
	}
	v, _, err := DecodeAppDevice(data)
	if err != nil {
		return SystemVersion{}, err
	}
	return SystemVersion{Version: v}, nil
}

func (c VphonedControl) Resolution(ctx context.Context) (Resolution, error) {
	// Screen geometry can change without an agent restart.
	ctx, cancel := context.WithTimeout(ctx, deviceReadTimeout)
	defer cancel()
	data, err := c.RPC(ctx, "device.screen", map[string]any{})
	var rejected *RPCRejection
	if errors.As(err, &rejected) && (rejected.Code == "not_found" || rejected.Code == "method_not_found") {
		data, err = c.RPC(ctx, "device.info", map[string]any{})
	}
	if err != nil {
		return Resolution{}, err
	}
	var info struct {
		WidthPoints  int        `json:"width"`
		HeightPoints int        `json:"height"`
		Width        int        `json:"screen_width"`
		Height       int        `json:"screen_height"`
		Screen       Resolution `json:"screen"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return Resolution{}, err
	}
	r := Resolution{Width: info.WidthPoints, Height: info.HeightPoints}
	if r.Width == 0 && r.Height == 0 {
		r = Resolution{Width: info.Width, Height: info.Height}
	}
	if r.Width == 0 && r.Height == 0 {
		r = info.Screen
	}
	if r.Width < 1 || r.Height < 1 || max(r.Width, r.Height) > 65536 {
		return Resolution{}, fmt.Errorf("%w: display.info", agentproto.ErrUnsupported)
	}
	return r, nil
}

func (c VphonedControl) LaunchApp(ctx context.Context, id string) (int64, error) {
	r, err := c.Launch(ctx, id)
	if err != nil {
		return 0, err
	}
	if r.PID <= 0 {
		return 0, errors.New("客体未返回应用进程号")
	}
	return int64(r.PID), nil
}

const legacyExchange = "/var/mobile/Media/Downloads/"

func (c VphonedControl) Upload(ctx context.Context, name string, src io.Reader, n int64) error {
	if !validExchange(name) || n < 0 || src == nil {
		return errors.New("无效的交换文件")
	}
	return c.Client.Upload(ctx, legacyExchange+name, io.LimitReader(src, n), n)
}
func (c VphonedControl) Download(ctx context.Context, name string, dst io.Writer, limit int64) error {
	if !validExchange(name) || dst == nil || limit < 0 {
		return errors.New("无效的交换文件")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+fileEndpoint(legacyExchange+name), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		return agentproto.ErrUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("客体下载返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return errors.New("客体下载超过大小上限")
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit))
	if err != nil {
		return err
	}
	if n == limit {
		var extra [1]byte
		if n, err := io.ReadFull(resp.Body, extra[:]); n != 0 || err != io.EOF {
			return errors.New("客体下载超过大小上限或未正常结束")
		}
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return io.ErrUnexpectedEOF
	}
	return ctx.Err()
}
