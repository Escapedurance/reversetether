package protocol

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestSecureHandshakeAndStream(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	wantHdr := NewHeader(ProtoTCP, net.ParseIP("1.1.1.1"), 443)

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	errCh := make(chan error, 1)
	go func() {
		var magic [4]byte
		if _, err := io.ReadFull(sConn, magic[:]); err != nil {
			errCh <- err
			return
		}
		if string(magic[:]) != SecureMagic {
			errCh <- ErrBadMagic
			return
		}
		hdr, accept, err := ServerSecureHandshake(sConn, key)
		if err != nil {
			errCh <- err
			return
		}
		if hdr.Proto != wantHdr.Proto || !hdr.IP().Equal(wantHdr.IP()) || hdr.Port != wantHdr.Port {
			errCh <- ErrBadAddr
			return
		}
		secSrv, err := accept(StatusOK)
		if err != nil {
			errCh <- err
			return
		}
		defer secSrv.Close()

		// 回显测试（跨多帧大数据）
		buf := make([]byte, 80*1024)
		if _, err := io.ReadFull(secSrv, buf); err != nil {
			errCh <- err
			return
		}
		_, err = secSrv.Write(buf)
		errCh <- err
	}()

	secCli, status, err := ClientSecureHandshake(cConn, key, wantHdr)
	if err != nil {
		t.Fatalf("ClientSecureHandshake: %v", err)
	}
	defer secCli.Close()
	if status != StatusOK {
		t.Fatalf("status = %d, want %d", status, StatusOK)
	}

	payload := bytes.Repeat([]byte("rvts-encrypted-payload-"), 4000)[:80*1024]
	if _, err := secCli.Write(payload); err != nil {
		t.Fatalf("client write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(secCli, got); err != nil {
		t.Fatalf("client read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo mismatch")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("server error: %v", err)
	}
}

func TestSecureHandshakeRejectsWrongKey(t *testing.T) {
	k1, _ := GenerateKey()
	k2, _ := GenerateKey()
	hdr := NewHeader(ProtoTCP, net.ParseIP("8.8.8.8"), 53)

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	srvErr := make(chan error, 1)
	go func() {
		var magic [4]byte
		if _, err := io.ReadFull(sConn, magic[:]); err != nil {
			srvErr <- err
			return
		}
		_, _, err := ServerSecureHandshake(sConn, k2)
		sConn.Close()
		srvErr <- err
	}()

	_, _, cliErr := ClientSecureHandshake(cConn, k1, hdr)
	if cliErr == nil {
		t.Fatal("期望错误密钥握手失败，实际成功")
	}
	if err := <-srvErr; err != ErrAuthFailed {
		t.Fatalf("服务端错误 = %v, 期望 ErrAuthFailed", err)
	}
}
