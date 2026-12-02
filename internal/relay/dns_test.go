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
