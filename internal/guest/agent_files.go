package guest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/Kuddev/sinapis/internal/agentproto"
)

const agentBlockSize = 256 << 10

type fileBlock struct {
	Transfer string `json:"transfer"`
	Path     string `json:"path"`
	Offset   int64  `json:"offset"`
	Data     []byte `json:"data,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

type fileReply struct {
	Offset *int64 `json:"offset"`
	Data   []byte `json:"data,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

func (c *AgentClient) beginTransfer(ctx context.Context, method, name string, limit int64) (fileBlock, error) {
	if err := ctx.Err(); err != nil {
		return fileBlock{}, err
	}
	if !validExchange(name) || limit < 0 {
		return fileBlock{}, errors.New("无效的客体交换目录相对路径或文件大小")
	}
	if !slices.Contains(c.Handshake().Capabilities, method) {
		return fileBlock{}, fmt.Errorf("%w: %s", agentproto.ErrUnsupported, method)
	}
	return fileBlock{Transfer: rand.Text(), Path: name}, nil
}

// Upload writes exactly size bytes. A separate digest block commits the staging file.
func (c *AgentClient) Upload(ctx context.Context, name string, src io.Reader, size int64) error {
	const method = "files.write"
	block, err := c.beginTransfer(ctx, method, name, size)
	if err != nil {
		return err
	}
	if src == nil {
		return errors.New("缺少上传来源")
	}
	sum := sha256.New()
	buf := make([]byte, min(size, agentBlockSize))
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		block.Data = buf[:min(int64(len(buf)), size-block.Offset)]
		if len(block.Data) > 0 {
			if _, err := io.ReadFull(src, block.Data); err != nil {
				return err
			}
			sum.Write(block.Data)
		} else {
			block.SHA256 = hex.EncodeToString(sum.Sum(nil))
		}
		var reply fileReply
		if err := c.request(ctx, method, block, &reply); err != nil {
			return err
		}
		block.Offset += int64(len(block.Data))
		if reply.Offset == nil || *reply.Offset != block.Offset || reply.SHA256 != block.SHA256 || len(reply.Data) != 0 {
			return errors.New("客体上传确认偏移或摘要不符")
		}
		if block.SHA256 != "" {
			return nil
		}
	}
}

// Download streams at most limit bytes. Publish the destination only on success.
func (c *AgentClient) Download(ctx context.Context, name string, dst io.Writer, limit int64) error {
	const method = "files.read"
	block, err := c.beginTransfer(ctx, method, name, limit)
	if err != nil {
		return err
	}
	if dst == nil {
		return errors.New("缺少下载目标")
	}
	sum := sha256.New()
	for {
		var reply fileReply
		if err := c.request(ctx, method, block, &reply); err != nil {
			return err
		}
		if reply.Offset == nil || *reply.Offset != block.Offset || len(reply.Data) > agentBlockSize || int64(len(reply.Data)) > limit-block.Offset {
			return errors.New("客体下载偏移或长度不符")
		}
		if reply.SHA256 != "" {
			if len(reply.Data) != 0 || reply.SHA256 != hex.EncodeToString(sum.Sum(nil)) {
				return errors.New("客体下载摘要不符")
			}
			return nil
		}
		if len(reply.Data) == 0 {
			return io.ErrNoProgress
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sum.Write(reply.Data)
		n, err := dst.Write(reply.Data)
		if err != nil {
			return err
		}
		if n != len(reply.Data) {
			return io.ErrShortWrite
		}
		block.Offset += int64(n)
	}
}

func validExchange(name string) bool {
	return fs.ValidPath(name) && name != "." && len(name) <= 4096 && !strings.ContainsAny(name, "\\:\x00\r\n")
}
