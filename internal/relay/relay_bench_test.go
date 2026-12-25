package relay

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
)

func buildTestClientHello(sni string) []byte {
	// 构造最小合法 TLS ClientHello，包含 server_name 扩展
	sniBytes := []byte(sni)
	ext := make([]byte, 9+len(sniBytes))
	binary.BigEndian.PutUint16(ext[0:2], 0x0000) // server_name
	binary.BigEndian.PutUint16(ext[2:4], uint16(5+len(sniBytes)))
	binary.BigEndian.PutUint16(ext[4:6], uint16(3+len(sniBytes)))
	ext[6] = 0x00
	binary.BigEndian.PutUint16(ext[7:9], uint16(len(sniBytes)))
	copy(ext[9:], sniBytes)

	body := make([]byte, 2+32+1+2+2+1+1+2+len(ext))
	p := 0
	body[p], body[p+1] = 0x03, 0x03
	p += 2 + 32
	body[p] = 0 // session id len
	p++
	binary.BigEndian.PutUint16(body[p:p+2], 2)
	p += 2
	body[p], body[p+1] = 0x13, 0x01
	p += 2
	body[p] = 1
	p++
	body[p] = 0
	p++
	binary.BigEndian.PutUint16(body[p:p+2], uint16(len(ext)))
	p += 2
	copy(body[p:], ext)

	hs := make([]byte, 4+len(body))
	hs[0] = 0x01
	hs[1] = byte(len(body) >> 16)
	hs[2] = byte(len(body) >> 8)
	hs[3] = byte(len(body))
	copy(hs[4:], body)

	rec := make([]byte, 5+len(hs))
	rec[0] = 0x16
	rec[1], rec[2] = 0x03, 0x01
	binary.BigEndian.PutUint16(rec[3:5], uint16(len(hs)))
	copy(rec[5:], hs)
	return rec
}

func BenchmarkSniffTLSSNI(b *testing.B) {
	pkt := buildTestClientHello("api.github.com")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if h := sniffTLSSNI(pkt); h == "" {
			b.Fatal("expected sni")
		}
	}
}

func BenchmarkSniffHTTPHost(b *testing.B) {
	req := []byte("GET /v1/assets/index.html HTTP/1.1\r\nUser-Agent: okhttp/4.12.0\r\nAccept: */*\r\nHost: cdn.example.com:8080\r\nConnection: keep-alive\r\n\r\n")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if h := sniffHTTPHost(req); h == "" {
			b.Fatal("expected host")
		}
	}
}

func BenchmarkIsDomesticHost(b *testing.B) {
	hosts := []string{
		"api.github.com",
		"www.google.com",
		"sns-webpic-qc.xhscdn.com",
		"api.bilibili.com",
		"142.250.190.46",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = isDomesticHost(hosts[i%len(hosts)])
	}
}

func BenchmarkDNSCacheGet(b *testing.B) {
	c := newDNSCache()
	q := buildTestQuery(0x1234, "api.github.com")
	resp := buildTestReply(q, []byte{140, 82, 112, 5}, 0)
	c.put(q, resp)

	// 换不同的事务 ID 模拟真实并发查询
	q2 := make([]byte, len(q))
	copy(q2, q)
	q2[0] ^= 0xff

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if r := c.get(q2); r == nil {
				b.Fatal("expected cache hit")
			}
		}
	})
}

func BenchmarkPipeStreams(b *testing.B) {
	srv := NewServer("", "", false, nil)
	payload := make([]byte, 64*1024)
	for i := range payload {
		payload[i] = byte(i)
	}

	b.ReportAllocs()
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c1, c2 := net.Pipe()
		r1, r2 := net.Pipe()

		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			srv.pipeStreams(c1, r1)
		}()
		go func() {
			defer wg.Done()
			_, _ = c2.Write(payload)
			_ = c2.Close()
		}()
		go func() {
			defer wg.Done()
			_, _ = io.Copy(io.Discard, r2)
			_ = r2.Close()
		}()
		wg.Wait()
	}
}
