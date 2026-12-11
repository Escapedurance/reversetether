package protocol

import (
	"bytes"
	"net"
	"testing"
)

func BenchmarkHeaderEncodeRead(b *testing.B) {
	h := NewHeader(ProtoTCP, net.IPv4(142, 250, 190, 46), 443)
	raw := h.Encode()
	var rd bytes.Reader

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = h.Encode()
		rd.Reset(raw)
		if _, err := ReadHeader(&rd); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFrameWriteRead(b *testing.B) {
	payload := make([]byte, 1200)
	var rw bytes.Buffer
	buf := make([]byte, 65535)

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rw.Reset()
		if err := WriteFrame(&rw, payload); err != nil {
			b.Fatal(err)
		}
		if _, err := ReadFrame(&rw, buf); err != nil {
			b.Fatal(err)
		}
	}
}
