package protocol

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MuxMagic 是多路复用主干连接的 4 字节魔数（与 RVTP/RVTS 并列，保持向后兼容）。
	MuxMagic = "RVTM"
	// MuxVersion 是当前多路复用协议版本。
	MuxVersion byte = 1

	muxFrameHeaderLen = 9 // Type(1) + StreamID(4) + Length(4)
	muxMaxPayload     = 32 * 1024
	muxInitWindow     = 2 << 20 // 2 MiB 每流初始流控窗口，提升高吞吐下的流水线填充率
	muxWindowStep     = muxInitWindow / 2
	muxMaxStreams     = 1024                  // 单条复用主干允许的最大并发逻辑流数，防连接风暴耗尽内存
	muxMaxRecvBuf     = muxInitWindow + 1<<20 // 单流最大未读接收缓冲（3 MiB），防恶意对端无视流控灌包触发 OOM
	muxPingInterval   = 15 * time.Second
	muxSmallWriteMax  = 256

	muxTypeOpen      byte = 1
	muxTypeData      byte = 2
	muxTypeWinUpdate byte = 3
	muxTypeFin       byte = 4
	muxTypeRst       byte = 5
	muxTypePing      byte = 6
	muxTypePong      byte = 7
)

var (
	ErrMuxClosed   = errors.New("protocol: mux session closed")
	ErrMuxProtocol = errors.New("protocol: invalid mux frame")
)

var muxDataPool = sync.Pool{
	New: func() any {
		b := make([]byte, muxMaxPayload)
		return &b
	},
}

// muxChunk 持有池化的数据帧缓冲，消费完后立即归还 muxDataPool，消除每帧堆分配。
type muxChunk struct {
	bp   *[]byte
	data []byte
}

// MuxSession 在单条底层 TCP 连接上复用多条独立的逻辑流（类似 Yamux），
// 消除每条 App 连接都经 adb reverse 建拆 socket 的开销，同时提供每流独立流控与半关闭支持。
type MuxSession struct {
	conn     net.Conn
	isClient bool

	r *bufio.Reader

	wMu sync.Mutex

	mu       sync.Mutex
	streams  map[uint32]*MuxStream
	nextID   uint32
	closed   bool
	closeErr error

	acceptCh chan *MuxStream
	pongCh   chan struct{}
	closedCh chan struct{}
	lastRecv atomic.Int64
}

// NewClientMux 在已连接的底层 conn 上写入 RVTM 握手并返回客户端复用会话。
func NewClientMux(conn net.Conn) (*MuxSession, error) {
	var hello [5]byte
	copy(hello[:4], MuxMagic)
	hello[4] = MuxVersion
	if _, err := conn.Write(hello[:]); err != nil {
		return nil, err
	}
	return newMuxSession(conn, true), nil
}

// NewServerMux 在已读出前 4 字节魔数 "RVTM" 的底层 conn 上校验版本并返回服务端复用会话。
func NewServerMux(conn net.Conn) (*MuxSession, error) {
	var ver [1]byte
	if _, err := io.ReadFull(conn, ver[:]); err != nil {
		return nil, err
	}
	if ver[0] != MuxVersion {
		return nil, ErrBadVersion
	}
	return newMuxSession(conn, false), nil
}

func newMuxSession(conn net.Conn, isClient bool) *MuxSession {
	s := &MuxSession{
		conn:     conn,
		isClient: isClient,
		r:        bufio.NewReaderSize(conn, 64*1024),
		streams:  make(map[uint32]*MuxStream),
		nextID:   1,
		acceptCh: make(chan *MuxStream, 256),
		pongCh:   make(chan struct{}, 1),
		closedCh: make(chan struct{}),
	}
	s.lastRecv.Store(time.Now().UnixNano())
	go s.readLoop()
	go s.keepaliveLoop()
	return s
}

// IsClosed 返回复用会话是否已关闭。
func (s *MuxSession) IsClosed() bool {
	select {
	case <-s.closedCh:
		return true
	default:
		return false
	}
}

// OpenStream 由客户端发起一条新的逻辑流（零 RTT，直接发送 Open 帧）。
func (s *MuxSession) OpenStream() (*MuxStream, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrMuxClosed
	}
	id := s.nextID
	s.nextID += 2
	st := newMuxStream(s, id)
	s.streams[id] = st
	s.mu.Unlock()

	if err := s.writeFrame(muxTypeOpen, id, nil); err != nil {
		s.removeStream(id)
		return nil, err
	}
	return st, nil
}

// AcceptStream 由服务端接收客户端新建的逻辑流。
func (s *MuxSession) AcceptStream() (*MuxStream, error) {
	select {
	case st := <-s.acceptCh:
		return st, nil
	case <-s.closedCh:
		return nil, ErrMuxClosed
	}
}

// Close 关闭整个复用会话与底层连接。
func (s *MuxSession) Close() error {
	s.closeWithErr(ErrMuxClosed)
	return nil
}

func (s *MuxSession) closeWithErr(err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.closeErr = err
	streams := make([]*MuxStream, 0, len(s.streams))
	for _, st := range s.streams {
		streams = append(streams, st)
	}
	s.streams = make(map[uint32]*MuxStream)
	close(s.closedCh)
	s.mu.Unlock()

	_ = s.conn.Close()
	for _, st := range streams {
		st.forceClose()
	}
}

func (s *MuxSession) removeStream(id uint32) {
	s.mu.Lock()
	delete(s.streams, id)
	s.mu.Unlock()
}

func (s *MuxSession) writeFrame(typ byte, id uint32, payload []byte) error {
	var err error
	if len(payload) <= muxSmallWriteMax {
		// 小控制帧/短载荷直接在栈上拼接为单次 Write，零拷贝且避免 writev 额外开销。
		var buf [muxFrameHeaderLen + muxSmallWriteMax]byte
		buf[0] = typ
		binary.BigEndian.PutUint32(buf[1:5], id)
		binary.BigEndian.PutUint32(buf[5:9], uint32(len(payload)))
		copy(buf[muxFrameHeaderLen:], payload)

		s.wMu.Lock()
		_, err = s.conn.Write(buf[:muxFrameHeaderLen+len(payload)])
		s.wMu.Unlock()
	} else {
		// 大载荷使用 net.Buffers（Linux writev / Windows WSASend）一次系统调用发出，省去 32KiB 中间拷贝。
		var hdr [muxFrameHeaderLen]byte
		hdr[0] = typ
		binary.BigEndian.PutUint32(hdr[1:5], id)
		binary.BigEndian.PutUint32(hdr[5:9], uint32(len(payload)))
		bufs := net.Buffers{hdr[:], payload}

		s.wMu.Lock()
		_, err = bufs.WriteTo(s.conn)
		s.wMu.Unlock()
	}
	if err != nil {
		s.closeWithErr(err)
	}
	return err
}

func (s *MuxSession) keepaliveLoop() {
	ticker := time.NewTicker(muxPingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.closedCh:
			return
		case <-s.pongCh:
			_ = s.writeFrame(muxTypePong, 0, nil)
		case <-ticker.C:
			if time.Since(time.Unix(0, s.lastRecv.Load())) > muxPingInterval*3 {
				s.closeWithErr(io.ErrUnexpectedEOF)
				return
			}
			if s.isClient {
				if err := s.writeFrame(muxTypePing, 0, nil); err != nil {
					return
				}
			}
		}
	}
}

func (s *MuxSession) readLoop() {
	var hdr [muxFrameHeaderLen]byte
	for {
		if _, err := io.ReadFull(s.r, hdr[:]); err != nil {
			s.closeWithErr(err)
			return
		}
		s.lastRecv.Store(time.Now().UnixNano())

		typ := hdr[0]
		id := binary.BigEndian.Uint32(hdr[1:5])
		length := binary.BigEndian.Uint32(hdr[5:9])
		if length > muxMaxPayload {
			s.closeWithErr(ErrMuxProtocol)
			return
		}

		switch typ {
		case muxTypeOpen:
			if length > 0 {
				if _, err := io.CopyN(io.Discard, s.r, int64(length)); err != nil {
					s.closeWithErr(err)
					return
				}
			}
			st := newMuxStream(s, id)
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			_, dup := s.streams[id]
			overLimit := len(s.streams) >= muxMaxStreams
			if !dup && !overLimit {
				s.streams[id] = st
			}
			s.mu.Unlock()
			if dup || overLimit {
				_ = s.writeFrame(muxTypeRst, id, nil)
				continue
			}
			select {
			case s.acceptCh <- st:
			case <-s.closedCh:
				return
			}

		case muxTypeData:
			if length == 0 {
				continue
			}
			bp := muxDataPool.Get().(*[]byte)
			buf := (*bp)[:length]
			if _, err := io.ReadFull(s.r, buf); err != nil {
				muxDataPool.Put(bp)
				s.closeWithErr(err)
				return
			}
			s.mu.Lock()
			st := s.streams[id]
			s.mu.Unlock()
			if st != nil {
				st.deliverData(muxChunk{bp: bp, data: buf})
			} else {
				muxDataPool.Put(bp)
			}

		case muxTypeWinUpdate:
			if length != 4 {
				s.closeWithErr(ErrMuxProtocol)
				return
			}
			var winBuf [4]byte
			if _, err := io.ReadFull(s.r, winBuf[:]); err != nil {
				s.closeWithErr(err)
				return
			}
			delta := int64(binary.BigEndian.Uint32(winBuf[:]))
			s.mu.Lock()
			st := s.streams[id]
			s.mu.Unlock()
			if st != nil && delta > 0 {
				st.addSendWindow(delta)
			}

		case muxTypeFin:
			if length > 0 {
				if _, err := io.CopyN(io.Discard, s.r, int64(length)); err != nil {
					s.closeWithErr(err)
					return
				}
			}
			s.mu.Lock()
			st := s.streams[id]
			s.mu.Unlock()
			if st != nil {
				st.deliverEOF()
			}

		case muxTypeRst:
			if length > 0 {
				if _, err := io.CopyN(io.Discard, s.r, int64(length)); err != nil {
					s.closeWithErr(err)
					return
				}
			}
			s.mu.Lock()
			st := s.streams[id]
			delete(s.streams, id)
			s.mu.Unlock()
			if st != nil {
				st.deliverReset()
			}

		case muxTypePing:
			if length > 0 {
				if _, err := io.CopyN(io.Discard, s.r, int64(length)); err != nil {
					s.closeWithErr(err)
					return
				}
			}
			// 非阻塞通知 keepaliveLoop 回复 Pong，绝不在 readLoop 中阻塞写连接。
			select {
			case s.pongCh <- struct{}{}:
			default:
			}

		case muxTypePong:
			if length > 0 {
				if _, err := io.CopyN(io.Discard, s.r, int64(length)); err != nil {
					s.closeWithErr(err)
					return
				}
			}
			// lastRecv 已更新，无需额外处理。

		default:
			s.closeWithErr(ErrMuxProtocol)
			return
		}
	}
}

// MuxStream 是复用会话中的单条逻辑流，实现 net.Conn 与 CloseWrite() 半关闭接口。
type MuxStream struct {
	sess *MuxSession
	id   uint32

	rMu       sync.Mutex
	rQueue    []muxChunk
	rHead     int
	rBuffered int64
	rEOF      bool
	rClosed   bool
	rConsumed int64
	rNotify   chan struct{}
	rDeadline atomic.Int64

	wMu       sync.Mutex
	wWindow   int64
	wClosed   bool
	wNotify   chan struct{}
	wDeadline atomic.Int64

	closeOnce sync.Once
}

func newMuxStream(sess *MuxSession, id uint32) *MuxStream {
	return &MuxStream{
		sess:    sess,
		id:      id,
		rNotify: make(chan struct{}, 1),
		wWindow: muxInitWindow,
		wNotify: make(chan struct{}, 1),
	}
}

func (st *MuxStream) signalRead() {
	select {
	case st.rNotify <- struct{}{}:
	default:
	}
}

func (st *MuxStream) signalWrite() {
	select {
	case st.wNotify <- struct{}{}:
	default:
	}
}

func releaseChunks(chunks []muxChunk) {
	for i := range chunks {
		if chunks[i].bp != nil {
			muxDataPool.Put(chunks[i].bp)
			chunks[i] = muxChunk{}
		}
	}
}

func (st *MuxStream) deliverData(chunk muxChunk) {
	st.rMu.Lock()
	overflow := st.rBuffered+int64(len(chunk.data)) > muxMaxRecvBuf
	accepted := !st.rClosed && !st.rEOF && !overflow
	if accepted {
		st.rQueue = append(st.rQueue, chunk)
		st.rBuffered += int64(len(chunk.data))
	}
	st.rMu.Unlock()
	if !accepted {
		if chunk.bp != nil {
			muxDataPool.Put(chunk.bp)
		}
		if overflow {
			_ = st.Close()
		}
		return
	}
	st.signalRead()
}

func (st *MuxStream) deliverEOF() {
	st.rMu.Lock()
	st.rEOF = true
	st.rMu.Unlock()
	st.signalRead()
}

// deliverReset 在收到对端 RST 时标记对端不再发送，但保留 rQueue 中已送达的残留数据供应用层读完。
func (st *MuxStream) deliverReset() {
	st.rMu.Lock()
	st.rEOF = true
	st.rMu.Unlock()
	st.signalRead()

	st.wMu.Lock()
	st.wClosed = true
	st.wMu.Unlock()
	st.signalWrite()
}

func (st *MuxStream) addSendWindow(delta int64) {
	st.wMu.Lock()
	st.wWindow += delta
	st.wMu.Unlock()
	st.signalWrite()
}

func (st *MuxStream) forceClose() {
	st.rMu.Lock()
	st.rClosed = true
	old := st.rQueue[st.rHead:]
	st.rQueue = nil
	st.rHead = 0
	st.rBuffered = 0
	st.rMu.Unlock()
	releaseChunks(old)
	st.signalRead()

	st.wMu.Lock()
	st.wClosed = true
	st.wMu.Unlock()
	st.signalWrite()
}

func (st *MuxStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		st.rMu.Lock()
		if st.rHead < len(st.rQueue) {
			head := &st.rQueue[st.rHead]
			n := copy(p, head.data)
			var doneBp *[]byte
			if n < len(head.data) {
				head.data = head.data[n:]
			} else {
				doneBp = head.bp
				st.rQueue[st.rHead] = muxChunk{}
				st.rHead++
				if st.rHead == len(st.rQueue) {
					// 队列排空时真正重置到索引 0，完整复用底层数组容量。
					st.rQueue = st.rQueue[:0]
					st.rHead = 0
				}
			}
			st.rBuffered -= int64(n)
			if st.rBuffered < 0 {
				st.rBuffered = 0
			}
			st.rConsumed += int64(n)
			var winDelta uint32
			if st.rConsumed >= muxWindowStep && !st.rEOF && !st.rClosed {
				winDelta = uint32(st.rConsumed)
				st.rConsumed = 0
			}
			st.rMu.Unlock()

			if doneBp != nil {
				muxDataPool.Put(doneBp)
			}
			if winDelta > 0 {
				var buf [4]byte
				binary.BigEndian.PutUint32(buf[:], winDelta)
				_ = st.sess.writeFrame(muxTypeWinUpdate, st.id, buf[:])
			}
			return n, nil
		}
		if st.rEOF {
			st.rMu.Unlock()
			return 0, io.EOF
		}
		if st.rClosed {
			st.rMu.Unlock()
			return 0, net.ErrClosed
		}
		st.rMu.Unlock()

		if err := waitWithDeadline(st.rNotify, st.sess.closedCh, st.rDeadline.Load()); err != nil {
			return 0, err
		}
	}
}

func (st *MuxStream) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		st.wMu.Lock()
		if st.wClosed {
			st.wMu.Unlock()
			return total, net.ErrClosed
		}
		avail := st.wWindow
		if avail <= 0 {
			st.wMu.Unlock()
			if err := waitWithDeadline(st.wNotify, st.sess.closedCh, st.wDeadline.Load()); err != nil {
				return total, err
			}
			continue
		}
		chunkLen := len(p)
		if chunkLen > muxMaxPayload {
			chunkLen = muxMaxPayload
		}
		if int64(chunkLen) > avail {
			chunkLen = int(avail)
		}
		st.wWindow -= int64(chunkLen)
		st.wMu.Unlock()

		if err := st.sess.writeFrame(muxTypeData, st.id, p[:chunkLen]); err != nil {
			return total, err
		}
		total += chunkLen
		p = p[chunkLen:]
	}
	return total, nil
}

// CloseWrite 发送 FIN 帧半关闭写方向，对端读完残留数据后收到 io.EOF，读方向继续可用。
func (st *MuxStream) CloseWrite() error {
	st.wMu.Lock()
	if st.wClosed {
		st.wMu.Unlock()
		return nil
	}
	st.wClosed = true
	st.wMu.Unlock()
	st.signalWrite()
	return st.sess.writeFrame(muxTypeFin, st.id, nil)
}

func (st *MuxStream) Close() error {
	st.closeOnce.Do(func() {
		st.rMu.Lock()
		hadEOF := st.rEOF
		st.rClosed = true
		old := st.rQueue[st.rHead:]
		st.rQueue = nil
		st.rHead = 0
		st.rBuffered = 0
		st.rMu.Unlock()
		releaseChunks(old)
		st.signalRead()

		st.wMu.Lock()
		wasWClosed := st.wClosed
		st.wClosed = true
		st.wMu.Unlock()
		st.signalWrite()

		st.sess.removeStream(st.id)
		if !st.sess.IsClosed() {
			// 对端尚未 EOF 时直接发送单帧 RST 即可同时终止双向流，避免连发 FIN+RST 两次系统调用。
			if !hadEOF {
				_ = st.sess.writeFrame(muxTypeRst, st.id, nil)
			} else if !wasWClosed {
				_ = st.sess.writeFrame(muxTypeFin, st.id, nil)
			}
		}
	})
	return nil
}

func (st *MuxStream) LocalAddr() net.Addr  { return st.sess.conn.LocalAddr() }
func (st *MuxStream) RemoteAddr() net.Addr { return st.sess.conn.RemoteAddr() }

func (st *MuxStream) SetDeadline(t time.Time) error {
	_ = st.SetReadDeadline(t)
	_ = st.SetWriteDeadline(t)
	return nil
}

func (st *MuxStream) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		st.rDeadline.Store(0)
	} else {
		st.rDeadline.Store(t.UnixNano())
	}
	st.signalRead()
	return nil
}

func (st *MuxStream) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		st.wDeadline.Store(0)
	} else {
		st.wDeadline.Store(t.UnixNano())
	}
	st.signalWrite()
	return nil
}

type muxTimeoutError struct{}

func (muxTimeoutError) Error() string   { return "i/o timeout" }
func (muxTimeoutError) Timeout() bool   { return true }
func (muxTimeoutError) Temporary() bool { return true }

var errMuxTimeout net.Error = muxTimeoutError{}

func waitWithDeadline(notify <-chan struct{}, closedCh <-chan struct{}, deadlineNano int64) error {
	if deadlineNano == 0 {
		select {
		case <-notify:
			return nil
		case <-closedCh:
			return net.ErrClosed
		}
	}
	rem := time.Until(time.Unix(0, deadlineNano))
	if rem <= 0 {
		return errMuxTimeout
	}
	timer := time.NewTimer(rem)
	defer timer.Stop()
	select {
	case <-notify:
		return nil
	case <-closedCh:
		return net.ErrClosed
	case <-timer.C:
		return errMuxTimeout
	}
}
