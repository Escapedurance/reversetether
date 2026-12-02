package relay

import "strings"

// domesticSuffixes 是需要走本机直连的国内域名后缀。
//
// 中继检测到本机代理后会给所有 TCP 流量套上游，好处是境外站点能通，
// 坏处是国内服务也被塞进境外出口。小红书、抖音这类 App 对海外 IP 有
// 风控：接口返回空、CDN 拒绝、页面一直转圈，表现就是"刷新不出来"。
//
// 这里只列明确属于国内、且套代理会出问题的后缀。匹配的是后缀而不是
// 关键字，所以 a.xiaohongshu.com 命中，fakexiaohongshu.com 不会命中。
var domesticSuffixes = []string{
	// 小红书
	"xiaohongshu.com", "xhscdn.com", "askdiandian.com",
	// 腾讯
	"qq.com", "tencent.com", "weixin.com", "wechat.com", "gtimg.cn",
	"qpic.cn", "qlogo.cn", "myqcloud.com", "tencent-cloud.com",
	"gcloudsdk.com", "gcloud.qq.com",
	// 阿里
	"alipay.com", "alipayobjects.com", "taobao.com", "tmall.com",
	"alicdn.com", "aliyun.com", "aliyuncs.com", "1688.com", "dingtalk.com",
	// 字节
	"douyin.com", "douyincdn.com", "bytedance.com", "snssdk.com",
	"byteimg.com", "ixigua.com", "feishu.cn", "larksuite.com",
	// 快手 / B 站 / 知乎 / 微博
	"kuaishou.com", "kwimgs.com", "kwaicdn.com",
	"bilibili.com", "biliapi.net", "hdslb.com", "bilivideo.com",
	"zhihu.com", "zhimg.com",
	"weibo.com", "weibo.cn", "sinaimg.cn", "sina.com.cn",
	// 电商 / 生活
	"jd.com", "360buyimg.com", "pddpic.com", "yangkeduo.com",
	"meituan.com", "meituan.net", "dianping.com", "ele.me",
	"12306.cn", "amap.com", "autonavi.com", "gaode.com",
	// 网易 / 小米 / 华为
	"163.com", "126.net", "netease.com", "mi.com", "xiaomi.com",
	"miui.com", "xiaomi.net",
	"huawei.com", "hicloud.com", "vmall.com",
	// 米哈游（崩坏 3 / 原神 / 星穹铁道）
	//
	// 游戏客户端启动时会先连 api-sdk / sdk-static 拉服务器列表，再连游戏
	// 网关（裸 TCP，如 IP:10012）。这些请求一旦从境外出口发出，米哈游
	// 风控会直接不回包，客户端只报「网络连接失败」而不给具体原因。
	"mihoyo.com", "hoyoverse.com", "bh3.com", "yuanshen.com",
	"hoyolab.com", "mihoyogift.com",
	// 米哈游反作弊通道（cschannel / nanjing 节点），走境外出口会被判定异常
	"anticheatexpert.com",
	// 其他国内游戏厂商
	"wanmei.com", "sdo.com", "ztgame.com", "leiting.com", "xindong.com",
	"kingsoft.com", "seasungames.com", "longtugame.com",
}

// isDomesticHost 判断目标是否应走本机直连。
//
// host 可能是域名或 IP。IP 无法从字符串判断归属，一律返回 false
// （走上游代理），避免把境外 IP 误判成国内。
func isDomesticHost(host string) bool {
	if host == "" || isNumericHost(host) {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, suffix := range domesticSuffixes {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	return false
}

// isNumericHost 判断 host 是不是裸 IP（含 IPv6 字面量）。
func isNumericHost(host string) bool {
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= '0' && c <= '9') || c == '.' || c == ':' || c == '[' || c == ']' ||
			(c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}
