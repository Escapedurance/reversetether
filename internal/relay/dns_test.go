package relay

import (
	"encoding/binary"
	"testing"
)

// buildTestQuery 组装一条 A 记录查询。
func buildTestQuery(id uint16, name string) []byte {
	q := make([]byte, 12)
	binary.BigEndian.PutUint16(q[0:2], id)
	binary.BigEndian.PutUint16(q[2:4], 0x0100) // RD
	binary.BigEndian.PutUint16(q[4:6], 1)      // QDCOUNT

	labels := splitLabels(name)
	for _, l := range labels {
		q = append(q, byte(len(l)))
		q = append(q, l...)
	}
	q = append(q, 0x00, 0x00, 0x01, 0x00, 0x01) // 根结尾 + A + IN
	return q
}

func splitLabels(name string) []string {
	var out []string
	cur := ""
	for i := 0; i < len(name); i++ {
		if name[i] == '.' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(name[i])
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// buildTestReply 用查询拼一条应答，answers 是 A 记录地址。
func buildTestReply(query []byte, answers []byte, rcode byte) []byte {
	resp := make([]byte, len(query))
	copy(resp, query)
	resp[2] = 0x81
	resp[3] = 0x80 | rcode
	n := len(answers) / 4
	binary.BigEndian.PutUint16(resp[6:8], uint16(n))

	for i := 0; i < n; i++ {
		resp = append(resp, 0xc0, 0x0c) // 指向问题里的域名
		resp = append(resp, 0x00, 0x01) // A
		resp = append(resp, 0x00, 0x01) // IN
		resp = append(resp, 0x00, 0x00, 0x00, 0x3c)
		resp = append(resp, 0x00, 0x04)
		resp = append(resp, answers[i*4:i*4+4]...)
	}
	return resp
}

func TestQName(t *testing.T) {
	cases := []struct {
		name  string
		want  string
		qtype uint16
	}{
		{"www.qq.com", "www.qq.com", 1},
		{"API.MiHoYo.com", "api.mihoyo.com", 1},
		{"a.b.c.d.example.org", "a.b.c.d.example.org", 1},
	}
	for _, c := range cases {
		q := buildTestQuery(0x1234, c.name)
		got, qtype, ok := qname(q)
		if !ok {
			t.Fatalf("%s: 解析失败", c.name)
		}
		if got != c.want {
			t.Errorf("%s: 得到 %q, 期望 %q", c.name, got, c.want)
		}
		if qtype != c.qtype {
			t.Errorf("%s: qtype=%d, 期望 %d", c.name, qtype, c.qtype)
		}
	}
}

func TestQNameRejectsShort(t *testing.T) {
	if _, _, ok := qname([]byte{1, 2, 3}); ok {
		t.Error("过短的报文不应解析成功")
	}
}

func TestDNSSuspicious(t *testing.T) {
	q := buildTestQuery(0x1234, "www.qq.com")

	cases := []struct {
		desc    string
		answers []byte
		rcode   byte
		want    bool
	}{
		{"正常公网地址", []byte{36, 155, 163, 177}, 0, false},
		{"全零地址被劫持", []byte{0, 0, 0, 0}, 0, true},
		{"回环地址被劫持", []byte{127, 0, 0, 1}, 0, true},
		{"私有地址被劫持", []byte{192, 168, 1, 1}, 0, true},
		{"SERVFAIL", nil, 2, true},
		{"空答案", nil, 0, true},
	}
	for _, c := range cases {
		resp := buildTestReply(q, c.answers, c.rcode)
		if got := dnsSuspicious(q, resp); got != c.want {
			t.Errorf("%s: 得到 %v, 期望 %v", c.desc, got, c.want)
		}
	}
}

func TestDNSCacheHitAndExpiry(t *testing.T) {
	c := newDNSCache()
	q := buildTestQuery(0x1234, "www.qq.com")
	resp := buildTestReply(q, []byte{36, 155, 163, 177}, 0)

	if got := c.get(q); got != nil {
		t.Fatal("空缓存不应命中")
	}

	c.put(q, resp)

	// 事务 ID 不同但域名/类型相同，应当命中同一缓存项。
	other := buildTestQuery(0xabcd, "www.qq.com")
	if got := c.get(other); got == nil {
		t.Fatal("同域名不同事务 ID 应命中缓存")
	}

	if got := c.get(buildTestQuery(0x1234, "api.mihoyo.com")); got != nil {
		t.Fatal("不同域名不应命中")
	}

	// 失败应答的缓存时间更短（5 秒），这里只验证它能被缓存。
	failQ := buildTestQuery(0x1235, "bad.example")
	c.put(failQ, buildTestReply(failQ, nil, 2))
	if got := c.get(failQ); got == nil {
		t.Fatal("失败应答应被短时缓存，避免反复重试打爆上游")
	}
}

// TestDNSCacheReturnsSameBytes 确认缓存返回的是原样应答，调用方不会被
// 二次拼装影响。
func TestDNSCacheReturnsSameBytes(t *testing.T) {
	c := newDNSCache()
	q := buildTestQuery(0x1234, "www.qq.com")
	resp := buildTestReply(q, []byte{1, 2, 3, 4}, 0)
	c.put(q, resp)

	got := c.get(q)
	if len(got) != len(resp) {
		t.Fatalf("长度 %d != %d", len(got), len(resp))
	}
	for i := range resp {
		if got[i] != resp[i] {
			t.Fatalf("字节 %d 不一致", i)
		}
	}
}

// TestDNSCacheRewritesTransactionID 是「解析第一次成功、之后全失败」的回归用例。
//
// 缓存按域名+类型存，命中时拿到的是首次查询的报文。解析器只认事务 ID 与
// 本次查询一致的应答，ID 不对就直接丢弃并当作超时，于是同一个域名在缓存
// 有效期内再也解析不出来。命中时必须把 ID 换成当前查询的 ID。
func TestDNSCacheRewritesTransactionID(t *testing.T) {
	c := newDNSCache()
	first := buildTestQuery(0x1234, "github.com")
	c.put(first, buildTestReply(first, []byte{20, 205, 243, 166}, 0))

	second := buildTestQuery(0xabcd, "github.com")
	got := c.get(second)
	if got == nil {
		t.Fatal("同域名不同事务 ID 应命中缓存")
	}
	if id := binary.BigEndian.Uint16(got[0:2]); id != 0xabcd {
		t.Fatalf("命中时未改写事务 ID: got %#x want %#x", id, 0xabcd)
	}

	// 改写必须发生在副本上，不能污染缓存里的原始报文。
	again := c.get(first)
	if id := binary.BigEndian.Uint16(again[0:2]); id != 0x1234 {
		t.Fatalf("缓存原始报文被污染: got %#x want %#x", id, 0x1234)
	}
}

func TestShouldPreferDoT(t *testing.T) {
	cases := []struct {
		desc    string
		dotOn   bool
		name    string
		hasName bool
		want    bool
	}{
		{"未启用 DoT 一律不优先", false, "play.googleapis.com", true, false},
		{"境外 Google Play 域名优先 DoT", true, "play.googleapis.com", true, true},
		{"Google 下载 CDN 域名优先 DoT", true, "redirector.gvt1.com", true, true},
		{"Google dl 域名优先 DoT", true, "dl.google.com", true, true},
		{"国内白名单域名走明文 DNS", true, "www.qq.com", true, false},
		{"国内小红书子域名走明文 DNS", true, "edith.xiaohongshu.com", true, false},
		{"解析不到域名时保守走 DoT", true, "", false, true},
	}
	for _, c := range cases {
		if got := shouldPreferDoT(c.dotOn, c.name, c.hasName); got != c.want {
			t.Errorf("%s: shouldPreferDoT(%v, %q, %v) = %v, want %v",
				c.desc, c.dotOn, c.name, c.hasName, got, c.want)
		}
	}
}

func TestResolveDNSBlocksHTTPSAndSVCBWhenQUICDisabled(t *testing.T) {
	srv := NewServerWithOptions(Options{UpstreamDNS: "223.5.5.5", AllowQUIC: false})
	for _, qt := range []uint16{dnsTypeAAAA, dnsTypeSVCB, dnsTypeHTTPS} {
		q := dnsTestQuery("play.googleapis.com", qt)
		resp := srv.resolveDNS(q)
		if len(resp) < 12 {
			t.Fatalf("qtype=%d 应返回有效 NODATA 报文", qt)
		}
		if rcode := resp[3] & 0x0f; rcode != 0 {
			t.Errorf("qtype=%d rcode=%d, want 0", qt, rcode)
		}
		if an := binary.BigEndian.Uint16(resp[6:8]); an != 0 {
			t.Errorf("qtype=%d ancount=%d, want 0", qt, an)
		}
	}

	if shouldReturnNoData(dnsTestQuery("play.googleapis.com", dnsTypeHTTPS), true, false) {
		t.Error("允许 QUIC 时不应拦截 HTTPS(65) 记录")
	}
	if !shouldReturnNoData(dnsTestQuery("play.googleapis.com", dnsTypeAAAA), true, false) {
		t.Error("允许 QUIC 但未开 IPv6 时仍应拦截 AAAA(28) 记录")
	}
	if shouldReturnNoData(dnsTestQuery("play.googleapis.com", dnsTypeAAAA), true, true) {
		t.Error("开启 IPv6 时应放行 AAAA(28) 记录")
	}
}
