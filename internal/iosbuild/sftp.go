package iosbuild

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	sftpInit          = 1
	sftpVersion       = 2
	sftpOpen          = 3
	sftpClose         = 4
	sftpRead          = 5
	sftpWrite         = 6
	sftpLstat         = 7
	sftpSetstat       = 9
	sftpOpendir       = 11
	sftpReaddir       = 12
	sftpRemove        = 13
	sftpMkdir         = 14
	sftpRename        = 18
	sftpReadlink      = 19
	sftpStatus        = 101
	sftpHandle        = 102
	sftpData          = 103
	sftpName          = 104
	sftpAttrs         = 105
	sftpOK            = 0
	sftpEOF           = 1
	maxSFTPPacket     = 1 << 20
	sftpWriteWindow   = 32
	sftpWriteChunk    = 32 << 10
	SFTPServerCommand = "/usr/libexec/sftp-server"
)

// SFTP expects the authenticated SSH exec channel for SFTPServerCommand. The
// upstream ramdisk's Dropbear has no subsystem entry; the SSH owner must exec
// that fixed program after binding the connection to the selected VM's ECID.
// Supplying a net.Conn adapter lets the SSH owner map deadlines and cancellation
// to its session. No FUSE, sshfs or host APFS driver is used.
type SFTP struct {
	conn        net.Conn
	mu          sync.Mutex
	next        uint32
	posixRename bool
}

type SFTPError struct {
	Code    uint32
	Message string
}

func (e *SFTPError) Error() string { return fmt.Sprintf("SFTP 状态 %d：%s", e.Code, e.Message) }

type RemoteFile struct {
	Name string
	Size uint64
	Mode uint32
}

func NewSFTP(ctx context.Context, conn net.Conn) (*SFTP, error) {
	s := &SFTP{conn: conn}
	s.mu.Lock()
	defer s.mu.Unlock()
	packet := put32(nil, 3)
	body, err := s.exchange(ctx, sftpInit, packet)
	if err != nil {
		return nil, err
	}
	if len(body) < 5 || body[0] != sftpVersion || binary.BigEndian.Uint32(body[1:5]) != 3 {
		conn.Close()
		return nil, errors.New("客体 SFTP 不是版本 3")
	}
	extensions := packetReader{data: body[5:]}
	for count := 0; len(extensions.data) > 0; count++ {
		if count >= 64 {
			conn.Close()
			return nil, errors.New("SFTP 扩展声明过多")
		}
		name, version := extensions.text(), extensions.text()
		if extensions.err != nil {
			conn.Close()
			return nil, extensions.err
		}
		if name == "posix-rename@openssh.com" && version == "1" {
			s.posixRename = true
		}
	}
	return s, nil
}
func (s *SFTP) Close() error { return s.conn.Close() }

func (s *SFTP) Readlink(ctx context.Context, name string) (string, error) {
	if err := remotePath(name); err != nil {
		return "", err
	}
	kind, body, err := s.call(ctx, sftpReadlink, putString(nil, []byte(name)))
	if err != nil {
		return "", err
	}
	if kind != sftpName {
		return "", errors.New("SFTP readlink did not return a name")
	}
	reader := packetReader{data: body}
	if reader.u32() != 1 {
		return "", errors.New("SFTP readlink returned multiple names")
	}
	target := reader.text()
	_ = reader.text()
	_ = reader.attrs()
	if reader.err != nil || len(reader.data) != 0 {
		return "", errors.New("malformed SFTP readlink reply")
	}
	return target, nil
}

func (s *SFTP) exchange(ctx context.Context, kind byte, body []byte) ([]byte, error) {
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
	if err := s.writePacket(kind, body); err != nil {
		return nil, err
	}
	return s.readPacket(nil)
}

func (s *SFTP) writePacket(kind byte, body []byte) error {
	packet := make([]byte, 5+len(body))
	copy(packet[5:], body)
	return s.sendPacket(kind, packet)
}

// sendPacket fills the reserved length and type, then drains the whole frame.
func (s *SFTP) sendPacket(kind byte, packet []byte) error {
	binary.BigEndian.PutUint32(packet, uint32(len(packet)-4))
	packet[4] = kind
	for len(packet) > 0 {
		n, err := s.conn.Write(packet)
		if err != nil {
			s.conn.Close()
			return err
		}
		if n == 0 {
			s.conn.Close()
			return io.ErrNoProgress
		}
		packet = packet[n:]
	}
	return nil
}

func (s *SFTP) readPacket(reuse []byte) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(s.conn, header[:]); err != nil {
		s.conn.Close()
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > maxSFTPPacket {
		s.conn.Close()
		return nil, errors.New("SFTP 响应超过大小限制")
	}
	var response []byte
	if int(length) <= cap(reuse) {
		response = reuse[:length]
	} else {
		response = make([]byte, length)
	}
	if _, err := io.ReadFull(s.conn, response); err != nil {
		s.conn.Close()
		return nil, err
	}
	return response, nil
}

// writeStream pipelines SFTP write packets using a continuous sliding window
// (up to sftpWriteWindow packets in flight) with zero batch-drain stalls.
// SFTP v3 permits out-of-order replies; every request ID must be acknowledged
// once with sftpOK before the stream succeeds.
func (s *SFTP) writeStream(ctx context.Context, handle []byte, source io.Reader, size int64) (err error) {
	if size == 0 {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	setDeadline := func() error {
		deadline := time.Now().Add(30 * time.Second)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		return s.conn.SetDeadline(deadline)
	}
	if err = setDeadline(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.conn.Close() })
	defer stop()

	totalChunks := (size + sftpWriteChunk - 1) / sftpWriteChunk
	var pendingMu sync.Mutex
	pending := make(map[uint32]struct{}, sftpWriteWindow)
	credits := make(chan struct{}, sftpWriteWindow)
	for range sftpWriteWindow {
		credits <- struct{}{}
	}
	recvErr := make(chan error, 1)
	go func() {
		var ack []byte
		for range totalChunks {
			response, e := s.readPacket(ack)
			if e != nil {
				recvErr <- e
				return
			}
			ack = response
			if len(response) < 5 || response[0] != sftpStatus {
				s.conn.Close()
				recvErr <- errors.New("SFTP 写入没有确认")
				return
			}
			id := binary.BigEndian.Uint32(response[1:5])
			pendingMu.Lock()
			_, ok := pending[id]
			if ok {
				delete(pending, id)
			}
			pendingMu.Unlock()
			if !ok {
				s.conn.Close()
				recvErr <- errors.New("SFTP 响应编号不匹配或重复")
				return
			}
			reader := packetReader{data: response[5:]}
			code := reader.u32()
			message := reader.text()
			_ = reader.text()
			if reader.err != nil {
				s.conn.Close()
				recvErr <- reader.err
				return
			}
			if len(reader.data) != 0 {
				s.conn.Close()
				recvErr <- errors.New("SFTP 写入确认格式无效")
				return
			}
			if code != sftpOK {
				s.conn.Close()
				recvErr <- &SFTPError{Code: code, Message: message}
				return
			}
			credits <- struct{}{}
		}
		recvErr <- nil
	}()

	var sendErr error
	// Read straight into the wire frame. Once Write returns, only the ID
	// remains in flight; even a partial final chunk can reuse this storage.
	const fixed = 5 + 4 // packet header and request ID
	capacity := fixed + 4 + len(handle) + 8 + 4 + int(min(size, sftpWriteChunk))
	prefix := putString(make([]byte, fixed, capacity), handle)
	var offset int64
	var sentCount int
	for offset < size {
		select {
		case <-credits:
		case e := <-recvErr:
			if e == nil {
				e = errors.New("SFTP 写入接收提前结束")
			}
			s.conn.Close()
			return e
		case <-ctx.Done():
			s.conn.Close()
			return errors.Join(ctx.Err(), <-recvErr)
		}
		chunk := int(min(int64(sftpWriteChunk), size-offset))
		header := put32(put64(prefix, uint64(offset)), uint32(chunk))
		packet := header[:len(header)+chunk]
		_, readErr := io.ReadFull(source, packet[len(header):])
		if readErr != nil {
			sendErr = readErr
			break
		}
		if sentCount%sftpWriteWindow == 0 {
			if e := setDeadline(); e != nil {
				sendErr = e
				break
			}
		}
		s.next++
		id := s.next
		pendingMu.Lock()
		pending[id] = struct{}{}
		pendingMu.Unlock()

		binary.BigEndian.PutUint32(packet[5:fixed], id)
		if e := s.sendPacket(sftpWrite, packet); e != nil {
			sendErr = e
			break
		}
		offset += int64(chunk)
		sentCount++
	}

	if sendErr != nil {
		s.conn.Close()
		rErr := <-recvErr
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.Join(sendErr, rErr)
	}
	if e := setDeadline(); e != nil {
		s.conn.Close()
		return errors.Join(e, <-recvErr)
	}
	return <-recvErr
}

func (s *SFTP) call(ctx context.Context, kind byte, body []byte) (byte, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	id := s.next
	body = append(put32(nil, id), body...)
	response, err := s.exchange(ctx, kind, body)
	if err != nil {
		return 0, nil, err
	}
	if len(response) < 5 || binary.BigEndian.Uint32(response[1:5]) != id {
		s.conn.Close()
		return 0, nil, errors.New("SFTP 响应编号不匹配")
	}
	if response[0] == sftpStatus {
		reader := packetReader{data: response[5:]}
		code := reader.u32()
		message := reader.text()
		_ = reader.text()
		if reader.err != nil {
			return 0, nil, reader.err
		}
		if code != sftpOK {
			return 0, nil, &SFTPError{Code: code, Message: message}
		}
	}
	return response[0], response[5:], nil
}

func remotePath(value string) error {
	if !strings.HasPrefix(value, "/") || path.Clean(value) != value || strings.ContainsAny(value, "\x00\r\n") {
		return errors.New("客体路径必须为规范绝对路径")
	}
	return nil
}
func put32(out []byte, n uint32) []byte { return binary.BigEndian.AppendUint32(out, n) }
func put64(out []byte, n uint64) []byte { return binary.BigEndian.AppendUint64(out, n) }
func putString(out []byte, value []byte) []byte {
	return append(put32(out, uint32(len(value))), value...)
}

type packetReader struct {
	data []byte
	err  error
}

func (p *packetReader) take(n int) []byte {
	if p.err != nil {
		return nil
	}
	if n < 0 || n > len(p.data) {
		p.err = errors.New("SFTP 响应字段越界")
		return nil
	}
	out := p.data[:n]
	p.data = p.data[n:]
	return out
}
func (p *packetReader) u32() uint32 {
	b := p.take(4)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint32(b)
}
func (p *packetReader) u64() uint64 {
	b := p.take(8)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}
func (p *packetReader) bytes() []byte { return p.take(int(p.u32())) }
func (p *packetReader) text() string  { return string(p.bytes()) }
func (p *packetReader) attrs() RemoteFile {
	var file RemoteFile
	flags := p.u32()
	if flags&1 != 0 {
		file.Size = p.u64()
	}
	if flags&2 != 0 {
		p.u32()
		p.u32()
	}
	if flags&4 != 0 {
		file.Mode = p.u32()
	}
	if flags&8 != 0 {
		p.u32()
		p.u32()
	}
	if flags&0x80000000 != 0 {
		n := p.u32()
		if n > 128 {
			p.err = errors.New("SFTP 扩展属性过多")
			return file
		}
		for range n {
			p.bytes()
			p.bytes()
		}
	}
	if flags&^uint32(0x8000000f) != 0 {
		p.err = errors.New("SFTP 属性标志无效")
	}
	return file
}

func (s *SFTP) open(ctx context.Context, name string, flags uint32) ([]byte, error) {
	if err := remotePath(name); err != nil {
		return nil, err
	}
	kind, body, err := s.call(ctx, sftpOpen, put32(put32(putString(nil, []byte(name)), flags), 0))
	if err != nil {
		return nil, err
	}
	if kind != sftpHandle {
		return nil, errors.New("SFTP 没有返回文件句柄")
	}
	reader := packetReader{data: body}
	handle := reader.bytes()
	if len(handle) == 0 {
		reader.err = errors.New("SFTP 空句柄")
	}
	return handle, reader.err
}
func (s *SFTP) closeHandle(ctx context.Context, handle []byte) error {
	kind, _, err := s.call(ctx, sftpClose, putString(nil, handle))
	if err == nil && kind != sftpStatus {
		err = errors.New("SFTP 关闭没有确认")
	}
	return err
}

func (s *SFTP) Stat(ctx context.Context, name string) (RemoteFile, error) {
	if err := remotePath(name); err != nil {
		return RemoteFile{}, err
	}
	kind, body, err := s.call(ctx, sftpLstat, putString(nil, []byte(name)))
	if err != nil {
		return RemoteFile{}, err
	}
	if kind != sftpAttrs {
		return RemoteFile{}, errors.New("SFTP 没有返回文件属性")
	}
	reader := packetReader{data: body}
	file := reader.attrs()
	file.Name = path.Base(name)
	return file, reader.err
}

// SetAttributes applies ownership before mode through the existing SFTP session.
// Separate requests preserve set-ID bits that an ownership change can clear.
func (s *SFTP) SetAttributes(ctx context.Context, name string, uid, gid, mode uint32) error {
	if err := remotePath(name); err != nil {
		return err
	}
	if mode&^uint32(07777) != 0 {
		return errors.New("客体文件权限无效")
	}
	if err := s.setFileAttributes(ctx, name, put32(put32(put32(nil, 2), uid), gid)); err != nil {
		return err
	}
	return s.setFileAttributes(ctx, name, put32(put32(nil, 4), mode))
}

func (s *SFTP) setFileAttributes(ctx context.Context, name string, attributes []byte) error {
	kind, response, err := s.call(ctx, sftpSetstat, append(putString(nil, []byte(name)), attributes...))
	if err != nil {
		return err
	}
	if kind != sftpStatus {
		return errors.New("SFTP 文件属性设置没有确认")
	}
	p := packetReader{data: response}
	_ = p.u32()
	_ = p.text()
	_ = p.text()
	if p.err != nil || len(p.data) != 0 {
		s.conn.Close()
		return errors.New("SFTP 文件属性确认格式无效")
	}
	return nil
}

// WriteFile uses exclusive create, preserving an existing guest file. A patch
// pipeline writes a sibling temporary file and explicitly renames it after its
// checksum and ownership are verified.
func (s *SFTP) WriteFile(ctx context.Context, name string, source io.Reader, size int64, mode uint32) (err error) {
	if size < 0 || mode&^uint32(07777) != 0 {
		return errors.New("客体写入大小或权限无效")
	}
	handle, err := s.open(ctx, name, 2|8|32)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = errors.Join(err, s.closeHandle(cleanup, handle))
	}()
	if err := s.writeStream(ctx, handle, source, size); err != nil {
		return err
	}
	var extra [1]byte
	if n, err := source.Read(extra[:]); n != 0 || err != io.EOF {
		return errors.New("写入内容与声明大小不符")
	}
	return s.setFileAttributes(ctx, name, put32(put32(nil, 4), mode))
}

func (s *SFTP) ReadDir(ctx context.Context, name string) ([]RemoteFile, error) {
	if err := remotePath(name); err != nil {
		return nil, err
	}
	kind, body, err := s.call(ctx, sftpOpendir, putString(nil, []byte(name)))
	if err != nil {
		return nil, err
	}
	if kind != sftpHandle {
		return nil, errors.New("SFTP 没有返回目录句柄")
	}
	reader := packetReader{data: body}
	handle := reader.bytes()
	if reader.err != nil {
		return nil, reader.err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.closeHandle(cleanup, handle)
	}()
	var entries []RemoteFile
	for {
		kind, body, err = s.call(ctx, sftpReaddir, putString(nil, handle))
		var status *SFTPError
		if errors.As(err, &status) && status.Code == sftpEOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		if kind != sftpName {
			return nil, errors.New("SFTP 没有返回目录条目")
		}
		reader = packetReader{data: body}
		count := reader.u32()
		if count == 0 || count > 4096 || len(entries)+int(count) > 16384 {
			return nil, errors.New("客体目录条目超过限制")
		}
		for range count {
			filename := reader.text()
			_ = reader.text()
			file := reader.attrs()
			if reader.err != nil {
				return nil, reader.err
			}
			if filename == "." || filename == ".." {
				continue
			}
			if filename == "" || path.Base(filename) != filename || strings.ContainsAny(filename, "\\\x00") {
				return nil, errors.New("客体目录条目名称无效")
			}
			file.Name = filename
			entries = append(entries, file)
		}
	}
}

// Rename replaces a guest file atomically only when the server advertises
// OpenSSH's POSIX rename extension. Standard SFTP v3 rename is used only when
// replace is false, so an existing destination is never silently removed.
func (s *SFTP) Rename(ctx context.Context, from, to string, replace bool) error {
	for _, name := range []string{from, to} {
		if err := remotePath(name); err != nil {
			return err
		}
	}
	payload := putString(putString(nil, []byte(from)), []byte(to))
	kind := byte(sftpRename)
	if replace {
		if !s.posixRename {
			return errors.New("客体 SFTP 不支持原子替换文件")
		}
		kind = 200
		payload = putString(nil, []byte("posix-rename@openssh.com"))
		payload = putString(putString(payload, []byte(from)), []byte(to))
	}
	reply, _, err := s.call(ctx, kind, payload)
	if err == nil && reply != sftpStatus {
		err = errors.New("SFTP 重命名没有确认")
	}
	return err
}

func (s *SFTP) Mkdir(ctx context.Context, name string, mode uint32) error {
	if err := remotePath(name); err != nil {
		return err
	}
	if mode&^0777 != 0 {
		return errors.New("客体目录权限无效")
	}
	kind, _, err := s.call(ctx, sftpMkdir, put32(put32(putString(nil, []byte(name)), 4), mode))
	if err == nil && kind != sftpStatus {
		err = errors.New("SFTP 建目录没有确认")
	}
	return err
}

func (s *SFTP) Remove(ctx context.Context, name string) error {
	if err := remotePath(name); err != nil {
		return err
	}
	kind, _, err := s.call(ctx, sftpRemove, putString(nil, []byte(name)))
	if err == nil && kind != sftpStatus {
		err = errors.New("SFTP 删除没有确认")
	}
	return err
}
