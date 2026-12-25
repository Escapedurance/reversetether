package protocol

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const (
	// SecureMagic 是加密认证隧道握手的 4 字节魔数（区别于明文 RVTP）。
	SecureMagic = "RVTS"
	// SecureVersion 是当前加密协议版本。
	SecureVersion = 2
	// KeySize 是预共享会话密钥长度（AES-256）。
	KeySize = 32
	// NonceSize 是每次握手交换的随机盐长度。
	NonceSize = 16
	// gcmNonceSize 是 AES-GCM 标准 12 字节随机数长度。
	gcmNonceSize = 12
	// maxSecureChunk 是单帧加密载荷上限（32 KiB），兼顾吞吐与内存占用。
	maxSecureChunk = 32 * 1024
	// secureFrameBufSize 是单帧最大编码长度：2B 长度头 + 32KiB 明文 + 16B GCM Tag。
	secureFrameBufSize = 2 + maxSecureChunk + 16
)

var secureBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, secureFrameBufSize)
		return &b
	},
}

// NewPSKAEAD 从 32 字节预共享密钥构造可并发复用的 AES-256-GCM AEAD，
// 避免每条新流握手时重复执行 AES 密钥扩展。
func NewPSKAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

var (
	ErrAuthFailed   = errors.New("protocol: tunnel authentication failed")
	ErrInvalidKey   = errors.New("protocol: key must be 32 bytes")
	ErrSecureFrame  = errors.New("protocol: invalid encrypted frame")
	ErrPlainBlocked = errors.New("protocol: plaintext tunnel rejected")
)

// GenerateKey 生成 32 字节随机会话密钥。
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("protocol: generate key: %w", err)
	}
	return key, nil
}

// deriveDirKey 从 PSK + 双方 Nonce + 方向标签派生独立的 32 字节会话密钥。
// 这样每条流、每个方向都使用完全不同的密钥，即使重用同一 PSK 也不会产生 nonce 碰撞。
func deriveDirKey(psk, clientNonce, serverNonce []byte, label string) [KeySize]byte {
	var buf [KeySize + NonceSize*2 + 16]byte
	n := copy(buf[:], psk)
	n += copy(buf[n:], clientNonce)
	n += copy(buf[n:], serverNonce)
	n += copy(buf[n:], label)
	return sha256.Sum256(buf[:n])
}

func makeSeqNonce(seq uint64) [gcmNonceSize]byte {
	var nonce [gcmNonceSize]byte
	binary.BigEndian.PutUint64(nonce[4:], seq)
	return nonce
}

// ClientSecureHandshake 由客户端（手机端）发起加密握手并升级连接：
//
//  1. 用 PSK + 随机 12B Nonce 以 AES-256-GCM 加密原始 Header（AAD="RVTS\x02"+clientNonce）
//  2. 发送：[RVTS(4)][Ver(1)][clientNonce(16)][hdrNonce(12)][cipherLen(2)][cipherHeader]
//  3. 接收服务端响应：[serverNonce(16)][respNonce(12)][encStatus(1+16)]
//  4. 用 PSK 验证服务端响应并读取状态字节，双方派生独立上下行密钥，返回加密的 net.Conn。
func ClientSecureHandshake(conn net.Conn, key []byte, hdr Header) (net.Conn, uint8, error) {
	aead, err := NewPSKAEAD(key)
	if err != nil {
		return nil, 0, err
	}
	return ClientSecureHandshakeWithAEAD(conn, key, aead, hdr)
}

// ClientSecureHandshakeWithAEAD 使用调用方预构建的 PSK AEAD 发起加密握手。
func ClientSecureHandshakeWithAEAD(conn net.Conn, key []byte, aead cipher.AEAD, hdr Header) (net.Conn, uint8, error) {
	if len(key) != KeySize {
		return nil, 0, ErrInvalidKey
	}
	if aead == nil {
		var err error
		aead, err = NewPSKAEAD(key)
		if err != nil {
			return nil, 0, err
		}
	}

	var clientNonce [NonceSize]byte
	if _, err := io.ReadFull(rand.Reader, clientNonce[:]); err != nil {
		return nil, 0, err
	}
	var hdrNonce [gcmNonceSize]byte
	if _, err := io.ReadFull(rand.Reader, hdrNonce[:]); err != nil {
		return nil, 0, err
	}

	var aadBuf [5 + NonceSize]byte
	copy(aadBuf[0:4], SecureMagic)
	aadBuf[4] = SecureVersion
	copy(aadBuf[5:], clientNonce[:])

	var plainHdrBuf [MaxHeaderLen]byte
	plainHdrLen := hdr.EncodeTo(plainHdrBuf[:])

	// 组装一次写出，全部在栈上完成，避免热路径堆分配。
	var pktBuf [5 + NonceSize + gcmNonceSize + 2 + MaxHeaderLen + 32]byte
	const encHdrOffset = 5 + NonceSize + gcmNonceSize + 2
	encHdr := aead.Seal(pktBuf[encHdrOffset:encHdrOffset], hdrNonce[:], plainHdrBuf[:plainHdrLen], aadBuf[:])

	copy(pktBuf[0:4], SecureMagic)
	pktBuf[4] = SecureVersion
	copy(pktBuf[5:5+NonceSize], clientNonce[:])
	copy(pktBuf[5+NonceSize:5+NonceSize+gcmNonceSize], hdrNonce[:])
	binary.BigEndian.PutUint16(pktBuf[5+NonceSize+gcmNonceSize:encHdrOffset], uint16(len(encHdr)))

	if _, err := conn.Write(pktBuf[:encHdrOffset+len(encHdr)]); err != nil {
		return nil, 0, err
	}

	// 读取服务端认证应答：serverNonce(16) + respNonce(12) + sealed(1 + overhead)。
	respLen := NonceSize + gcmNonceSize + 1 + aead.Overhead()
	var respArr [NonceSize + gcmNonceSize + 1 + 32]byte
	respBuf := respArr[:respLen]
	if _, err := io.ReadFull(conn, respBuf); err != nil {
		return nil, 0, err
	}
	serverNonce := respBuf[:NonceSize]
	respNonce := respBuf[NonceSize : NonceSize+gcmNonceSize]
	encStatus := respBuf[NonceSize+gcmNonceSize:]

	var respAAD [5 + NonceSize*2]byte
	copy(respAAD[0:4], SecureMagic)
	respAAD[4] = SecureVersion
	copy(respAAD[5:5+NonceSize], clientNonce[:])
	copy(respAAD[5+NonceSize:], serverNonce)

	var plainStatusBuf [1]byte
	plainStatus, err := aead.Open(plainStatusBuf[:0], respNonce, encStatus, respAAD[:])
	if err != nil || len(plainStatus) != 1 {
		return nil, 0, ErrAuthFailed
	}

	c2sKey := deriveDirKey(key, clientNonce[:], serverNonce, "rvts-c2s")
	s2cKey := deriveDirKey(key, clientNonce[:], serverNonce, "rvts-s2c")
	sc, err := newSecureConn(conn, c2sKey[:], s2cKey[:])
	if err != nil {
		return nil, 0, err
	}
	return sc, plainStatus[0], nil
}

// ServerSecureHandshake 服务端解析已读取前 4 字节魔数 "RVTS" 之后的加密握手。
// 返回解析出的 Header 以及用于在建立目标连接后发送加密状态并升级流的函数。
func ServerSecureHandshake(conn net.Conn, key []byte) (*Header, func(status uint8) (net.Conn, error), error) {
	aead, err := NewPSKAEAD(key)
	if err != nil {
		return nil, nil, err
	}
	return ServerSecureHandshakeWithAEAD(conn, key, aead)
}

// ServerSecureHandshakeWithAEAD 使用调用方预构建的 PSK AEAD 解析加密握手。
func ServerSecureHandshakeWithAEAD(conn net.Conn, key []byte, aead cipher.AEAD) (*Header, func(status uint8) (net.Conn, error), error) {
	if len(key) != KeySize {
		return nil, nil, ErrInvalidKey
	}
	if aead == nil {
		var err error
		aead, err = NewPSKAEAD(key)
		if err != nil {
			return nil, nil, err
		}
	}

	// 魔数 4 字节已由调用方读出，接下来读 Ver(1) + clientNonce(16) + hdrNonce(12) + cipherLen(2) = 31 字节。
	var prefix [1 + NonceSize + gcmNonceSize + 2]byte
	if _, err := io.ReadFull(conn, prefix[:]); err != nil {
		return nil, nil, err
	}
	if prefix[0] != SecureVersion {
		return nil, nil, ErrBadVersion
	}
	var clientNonce [NonceSize]byte
	copy(clientNonce[:], prefix[1:1+NonceSize])
	hdrNonce := prefix[1+NonceSize : 1+NonceSize+gcmNonceSize]
	encLen := int(binary.BigEndian.Uint16(prefix[1+NonceSize+gcmNonceSize:]))
	if encLen <= aead.Overhead() || encLen > 128 {
		return nil, nil, ErrAuthFailed
	}

	var encHdrArr [128]byte
	encHdr := encHdrArr[:encLen]
	if _, err := io.ReadFull(conn, encHdr); err != nil {
		return nil, nil, err
	}

	var aadBuf [5 + NonceSize]byte
	copy(aadBuf[0:4], SecureMagic)
	aadBuf[4] = SecureVersion
	copy(aadBuf[5:], clientNonce[:])

	plainHdr, err := aead.Open(encHdr[:0], hdrNonce, encHdr, aadBuf[:])
	if err != nil {
		return nil, nil, ErrAuthFailed
	}
	hdr, err := ReadHeader(bytes.NewReader(plainHdr))
	if err != nil {
		return nil, nil, err
	}

	accept := func(status uint8) (net.Conn, error) {
		var serverNonce [NonceSize]byte
		if _, err := io.ReadFull(rand.Reader, serverNonce[:]); err != nil {
			return nil, err
		}
		var respNonce [gcmNonceSize]byte
		if _, err := io.ReadFull(rand.Reader, respNonce[:]); err != nil {
			return nil, err
		}
		var respAAD [5 + NonceSize*2]byte
		copy(respAAD[0:4], SecureMagic)
		respAAD[4] = SecureVersion
		copy(respAAD[5:5+NonceSize], clientNonce[:])
		copy(respAAD[5+NonceSize:], serverNonce[:])

		var respArr [NonceSize + gcmNonceSize + 1 + 32]byte
		copy(respArr[0:NonceSize], serverNonce[:])
		copy(respArr[NonceSize:NonceSize+gcmNonceSize], respNonce[:])
		var stByte [1]byte
		stByte[0] = status
		encStatus := aead.Seal(respArr[NonceSize+gcmNonceSize:NonceSize+gcmNonceSize], respNonce[:], stByte[:], respAAD[:])
		if _, err := conn.Write(respArr[:NonceSize+gcmNonceSize+len(encStatus)]); err != nil {
			return nil, err
		}
		if status != StatusOK {
			return conn, nil
		}
		c2sKey := deriveDirKey(key, clientNonce[:], serverNonce[:], "rvts-c2s")
		s2cKey := deriveDirKey(key, clientNonce[:], serverNonce[:], "rvts-s2c")
		// 服务端写方向用 s2cKey，读方向用 c2sKey。
		return newSecureConn(conn, s2cKey[:], c2sKey[:])
	}

	return hdr, accept, nil
}

// SecureConn 是基于 AES-256-GCM 的分帧认证加密连接包装。
//
// 帧格式：[2 字节明文长度 N (1..32768)][AES-256-GCM 密文 (N + 16 字节 Tag)]
// 每方向使用严格递增的 64 位序号作为 Nonce，天然防重放与乱序篡改。
type SecureConn struct {
	net.Conn
	wAEAD cipher.AEAD
	rAEAD cipher.AEAD

	wMu  sync.Mutex
	wSeq uint64

	rMu    sync.Mutex
	rSeq   uint64
	rBufBp *[]byte
	rLeft  []byte
}

func newSecureConn(conn net.Conn, writeKey, readKey []byte) (*SecureConn, error) {
	wb, err := aes.NewCipher(writeKey)
	if err != nil {
		return nil, err
	}
	wAEAD, err := cipher.NewGCM(wb)
	if err != nil {
		return nil, err
	}
	rb, err := aes.NewCipher(readKey)
	if err != nil {
		return nil, err
	}
	rAEAD, err := cipher.NewGCM(rb)
	if err != nil {
		return nil, err
	}
	return &SecureConn{
		Conn:  conn,
		wAEAD: wAEAD,
		rAEAD: rAEAD,
	}, nil
}

// Write 将明文按上限切块并加密写出（按次借用池化缓冲，空闲连接不占用内存）。
func (c *SecureConn) Write(p []byte) (int, error) {
	c.wMu.Lock()
	defer c.wMu.Unlock()

	bp := secureBufPool.Get().(*[]byte)
	defer secureBufPool.Put(bp)
	wBuf := *bp

	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxSecureChunk {
			chunk = chunk[:maxSecureChunk]
		}
		nonce := makeSeqNonce(c.wSeq)
		c.wSeq++

		need := 2 + len(chunk) + c.wAEAD.Overhead()
		if cap(wBuf) < need {
			wBuf = make([]byte, need)
			*bp = wBuf
		}
		frame := wBuf[:2]
		binary.BigEndian.PutUint16(frame, uint16(len(chunk)))
		frame = c.wAEAD.Seal(frame, nonce[:], chunk, frame[:2])

		if _, err := c.Conn.Write(frame); err != nil {
			return total, err
		}
		total += len(chunk)
		p = p[len(chunk):]
	}
	return total, nil
}

// Read 解密并读取明文数据（按次借用池化缓冲，仅在存在未读完残片时暂留）。
func (c *SecureConn) Read(p []byte) (int, error) {
	c.rMu.Lock()
	defer c.rMu.Unlock()

	if len(c.rLeft) > 0 {
		n := copy(p, c.rLeft)
		c.rLeft = c.rLeft[n:]
		if len(c.rLeft) == 0 && c.rBufBp != nil {
			secureBufPool.Put(c.rBufBp)
			c.rBufBp = nil
		}
		return n, nil
	}

	var lenBuf [2]byte
	if _, err := io.ReadFull(c.Conn, lenBuf[:]); err != nil {
		return 0, err
	}
	plainLen := int(binary.BigEndian.Uint16(lenBuf[:]))
	if plainLen == 0 || plainLen > maxSecureChunk {
		return 0, ErrSecureFrame
	}

	encLen := plainLen + c.rAEAD.Overhead()
	bp := secureBufPool.Get().(*[]byte)
	rBuf := *bp
	if cap(rBuf) < encLen {
		rBuf = make([]byte, encLen)
		*bp = rBuf
	}
	enc := rBuf[:encLen]
	if _, err := io.ReadFull(c.Conn, enc); err != nil {
		secureBufPool.Put(bp)
		return 0, err
	}

	nonce := makeSeqNonce(c.rSeq)
	c.rSeq++

	plain, err := c.rAEAD.Open(enc[:0], nonce[:], enc, lenBuf[:])
	if err != nil {
		secureBufPool.Put(bp)
		return 0, ErrSecureFrame
	}

	n := copy(p, plain)
	if n < len(plain) {
		c.rBufBp = bp
		c.rLeft = plain[n:]
	} else {
		secureBufPool.Put(bp)
	}
	return n, nil
}

// CloseWrite 透传半关闭，保持隧道原有的零泄漏回收行为。
func (c *SecureConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}
