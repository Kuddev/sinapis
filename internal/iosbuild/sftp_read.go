package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	sftpReadWindow = 16
	sftpReadChunk  = 32 << 10
)

type sftpReadReply struct {
	requested uint32
	data      []byte
	eof       bool
}

// ReadFile bounds in-flight data to 512 KiB, reorders replies by request ID and
// fills short reads at their exact offsets. A byte beyond limit is still probed
// so a file that grew during hashing cannot be accepted as a complete prefix.
func (s *SFTP) ReadFile(ctx context.Context, name string, out io.Writer, limit int64) (total int64, err error) {
	if limit < 0 {
		return 0, errors.New("读取上限不能为负")
	}
	handle, err := s.open(ctx, name, 1)
	if err != nil {
		return 0, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = errors.Join(err, s.closeHandle(cleanup, handle))
	}()
	// Replies borrow packets in arrival order until the whole window is
	// consumed. A short-read retry must not overwrite a later reply.
	var packets [sftpReadWindow][]byte
	var retry [1][]byte
	for {
		size := min(int64(sftpReadWindow*sftpReadChunk), limit-total)
		if size < sftpReadWindow*sftpReadChunk {
			size++
		}
		replies, err := s.readWindow(ctx, handle, total, size, packets[:])
		if err != nil {
			return total, err
		}
		for i, reply := range replies {
			remaining := reply.requested
			for {
				if err := ctx.Err(); err != nil {
					return total, err
				}
				if reply.eof {
					for _, later := range replies[i+1:] {
						if !later.eof {
							s.conn.Close()
							return total, errors.New("SFTP 在文件结束位置之后返回数据")
						}
					}
					return total, nil
				}
				if int64(len(reply.data)) > limit-total {
					return total, errors.New("客体文件超过读取上限")
				}
				n, err := out.Write(reply.data)
				if n < 0 || n > len(reply.data) {
					return total, errors.New("invalid SFTP output write count")
				}
				total += int64(n)
				if err != nil {
					return total, err
				}
				if n != len(reply.data) {
					return total, io.ErrShortWrite
				}
				remaining -= uint32(n)
				if remaining == 0 {
					break
				}
				// SFTP permits a short DATA packet before EOF; fill that gap before
				// publishing already received bytes at the next scheduled offset.
				fill, err := s.readWindow(ctx, handle, total, int64(remaining), retry[:])
				if err != nil {
					return total, err
				}
				reply = fill[0]
			}
		}
	}
}

func (s *SFTP) readWindow(ctx context.Context, handle []byte, offset, size int64, packets [][]byte) (replies []sftpReadReply, err error) {
	if offset < 0 || size <= 0 || len(packets) > sftpReadWindow || size > int64(len(packets))*sftpReadChunk {
		return nil, errors.New("invalid SFTP read window")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := s.conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { s.conn.Close() })
	defer stop()
	var requests [][]byte
	pending := make(map[uint32]int)
	for size > 0 {
		n := uint32(min(int64(sftpReadChunk), size))
		s.next++
		pending[s.next] = len(requests)
		requests = append(requests, put32(put64(putString(put32(nil, s.next), handle), uint64(offset)), n))
		replies = append(replies, sftpReadReply{requested: n})
		offset += int64(n)
		size -= int64(n)
	}
	written := make(chan error, 1)
	go func() {
		for _, request := range requests {
			if err := s.writePacket(sftpRead, request); err != nil {
				written <- err
				return
			}
		}
		written <- nil
	}()
	defer func() {
		if err != nil {
			s.conn.Close()
		}
		err = errors.Join(err, <-written, ctx.Err())
	}()
	for slot := range requests {
		response, err := s.readPacket(packets[slot])
		if err != nil {
			return nil, err
		}
		if len(response) < 5 {
			return nil, errors.New("SFTP 读取响应缺少编号")
		}
		id := binary.BigEndian.Uint32(response[1:5])
		index, ok := pending[id]
		if !ok {
			return nil, errors.New("SFTP 读取响应编号不匹配或重复")
		}
		delete(pending, id)
		reader := packetReader{data: response[5:]}
		switch response[0] {
		case sftpData:
			data := reader.bytes()
			if reader.err != nil || len(reader.data) != 0 || len(data) > int(replies[index].requested) {
				return nil, errors.New("SFTP 读取数据格式或长度无效")
			}
			if len(data) == 0 {
				return nil, io.ErrNoProgress
			}
			packets[slot] = response
			replies[index].data = data
		case sftpStatus:
			code, message := reader.u32(), reader.text()
			_ = reader.text()
			if reader.err != nil || len(reader.data) != 0 {
				return nil, errors.New("SFTP 读取状态格式无效")
			}
			if code != sftpEOF {
				return nil, &SFTPError{Code: code, Message: message}
			}
			replies[index].eof = true
		default:
			return nil, errors.New("SFTP 读取没有返回数据或文件结束状态")
		}
	}
	return replies, nil
}
