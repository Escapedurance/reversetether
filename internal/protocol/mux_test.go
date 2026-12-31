package protocol

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func muxPair(t *testing.T) (*MuxSession, *MuxSession) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	srvCh := make(chan *MuxSession, 1)
	errCh := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		var magic [4]byte
		if _, err := io.ReadFull(c, magic[:]); err != nil {
			_ = c.Close()
			errCh <- err
			return
		}
		if string(magic[:]) != MuxMagic {
			_ = c.Close()
			errCh <- ErrBadMagic
			return
		}
		sess, err := NewServerMux(c)
		if err != nil {
			_ = c.Close()
			errCh <- err
			return
		}
		srvCh <- sess
	}()

	rawClient, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	cli, err := NewClientMux(rawClient)
	if err != nil {
		t.Fatalf("NewClientMux: %v", err)
	}
	select {
	case err := <-errCh:
		t.Fatalf("server mux failed: %v", err)
		return nil, nil
	case srv := <-srvCh:
		t.Cleanup(func() {
			_ = cli.Close()
			_ = srv.Close()
		})
		return cli, srv
	case <-time.After(3 * time.Second):
		t.Fatal("server mux timeout")
		return nil, nil
	}
}

func TestMuxConcurrentLargeTransferAndHalfClose(t *testing.T) {
	cli, srv := muxPair(t)

	// 4 条并发流，每条传输 3 MiB（远超 1 MiB 初始窗口），同时验证 CloseWrite 半关闭与流控更新。
	const (
		numStreams = 4
		payloadLen = 3 << 20
	)

	go func() {
		for {
			st, err := srv.AcceptStream()
			if err != nil {
				return
			}
			go func(s *MuxStream) {
				defer s.Close()
				_, _ = io.Copy(s, s)
				_ = s.CloseWrite()
			}(st)
		}
	}()

	var wg sync.WaitGroup
	wg.Add(numStreams)
	for i := 0; i < numStreams; i++ {
		go func(idx int) {
			defer wg.Done()
			payload := make([]byte, payloadLen)
			if _, err := rand.Read(payload); err != nil {
				t.Errorf("stream %d rand: %v", idx, err)
				return
			}

			st, err := cli.OpenStream()
			if err != nil {
				t.Errorf("stream %d open: %v", idx, err)
				return
			}
			defer st.Close()

			writeErr := make(chan error, 1)
			go func() {
				if _, err := st.Write(payload); err != nil {
					writeErr <- err
					return
				}
				writeErr <- st.CloseWrite()
			}()

			got, err := io.ReadAll(st)
			if err != nil {
				t.Errorf("stream %d read: %v", idx, err)
				return
			}
			if err := <-writeErr; err != nil {
				t.Errorf("stream %d write: %v", idx, err)
				return
			}
			if !bytes.Equal(got, payload) {
				t.Errorf("stream %d mismatch: got %d bytes, want %d", idx, len(got), len(payload))
			}
		}(i)
	}
	wg.Wait()
}

func TestMuxReadDeadline(t *testing.T) {
	cli, srv := muxPair(t)
	go func() {
		st, err := srv.AcceptStream()
		if err == nil {
			defer st.Close()
			time.Sleep(500 * time.Millisecond)
		}
	}()

	st, err := cli.OpenStream()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	_ = st.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	var buf [16]byte
	_, err = st.Read(buf[:])
	ne, ok := err.(net.Error)
	if !ok || !ne.Timeout() {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestMuxRecvBufferOverflowClosesStream(t *testing.T) {
	cli, srv := muxPair(t)
	srvStreamCh := make(chan *MuxStream, 1)
	go func() {
		st, err := srv.AcceptStream()
		if err == nil {
			srvStreamCh <- st
		}
	}()

	st, err := cli.OpenStream()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	srvSt := <-srvStreamCh
	defer srvSt.Close()

	// 绕过发送端流控，直接向服务端灌入超过 muxMaxRecvBuf 的数据帧，验证接收端触发保护关闭流。
	chunk := make([]byte, muxMaxPayload)
	frames := (muxMaxRecvBuf / muxMaxPayload) + 2
	for i := 0; i < frames; i++ {
		if err := cli.writeFrame(muxTypeData, st.id, chunk); err != nil {
			break
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srvSt.rMu.Lock()
		closed := srvSt.rClosed
		buf := srvSt.rBuffered
		srvSt.rMu.Unlock()
		if closed {
			if buf != 0 {
				t.Fatalf("流关闭后 rBuffered 应归零，实际=%d", buf)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("超限灌包未触发 MuxStream 接收缓冲保护关闭")
}

func BenchmarkMuxStreamThroughput(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()

	srvDone := make(chan *MuxSession, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		var magic [4]byte
		if _, err := io.ReadFull(c, magic[:]); err != nil {
			_ = c.Close()
			return
		}
		sess, err := NewServerMux(c)
		if err != nil {
			_ = c.Close()
			return
		}
		srvDone <- sess
		st, err := sess.AcceptStream()
		if err != nil {
			return
		}
		defer st.Close()
		buf := make([]byte, 32*1024)
		for {
			n, err := st.Read(buf)
			if n > 0 {
				if _, wErr := st.Write(buf[:n]); wErr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	raw, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	cli, err := NewClientMux(raw)
	if err != nil {
		b.Fatal(err)
	}
	defer cli.Close()
	srv := <-srvDone
	defer srv.Close()

	st, err := cli.OpenStream()
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()

	payload := make([]byte, 32*1024)
	recv := make([]byte, 32*1024)

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.Write(payload); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(st, recv); err != nil {
			b.Fatal(err)
		}
	}
}
