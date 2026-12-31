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
	// 政务 / 教育 / 科研机构（境外 IP 普遍拒绝访问）
	"gov.cn", "edu.cn", "org.cn", "ac.cn",
	// 小红书
	"xiaohongshu.com", "xhscdn.com", "xhscdn.net", "askdiandian.com", "fegine.com",
	// 腾讯 / 微信 / 企业微信 / 腾讯会议 / 腾讯云
	"qq.com", "tencent.com", "weixin.com", "wechat.com", "wework.com",
	"voovmeeting.com", "gtimg.cn", "gtimg.com", "qpic.cn", "qlogo.cn",
	"myqcloud.com", "tencent-cloud.com", "qcloud.com", "qcloudcdn.com",
	"cdngslb.com", "dnsv1.com", "gcloudsdk.com", "gcloud.qq.com",
	// 阿里 / 支付宝 / 淘宝 / 闲鱼 / 钉钉 / 阿里云
	"alipay.com", "alipayobjects.com", "alipaydns.com", "antgroup.com", "antfin.com",
	"taobao.com", "taobaocdn.com", "tbcdn.cn", "tbcache.com", "tmall.com", "tmall.hk",
	"goofish.com", "mmstat.com", "alicdn.com", "alicdn.net", "aliyun.com", "aliyuncs.com",
	"alikunlun.com", "kunluncan.com", "kunlunar.com", "kunlunsl.com",
	"1688.com", "dingtalk.com", "cainiao.com", "fliggy.com", "freshippo.com",
	// 字节 / 抖音 / 头条 / 飞书 / 火山引擎
	"douyin.com", "iesdouyin.com", "amemv.com", "douyincdn.com",
	"douyinpic.com", "douyinvod.com", "douyinstatic.com",
	"bytedance.com", "bytedance.net", "snssdk.com", "zijieapi.com",
	"byteimg.com", "bytecdntp.com", "bytednsdoc.com", "bytegoofy.com", "bytefcdn.com",
	"pstatp.com", "zjcdn.com", "toutiao.com", "toutiaoapi.com", "toutiaostatic.com",
	"pglstatp-toutiao.com", "csjplatform.com", "ixigua.com", "fanqienovel.com",
	"dongchedi.com", "feishu.cn", "feishucdn.com", "larksuite.com",
	"volcengine.com", "volccdn.com",
	// 快手 / B 站 / 知乎 / 微博 / 长视频与直播
	"kuaishou.com", "kwimgs.com", "kwaicdn.com", "ksapisrv.com",
	"yximgs.com", "gifshow.com", "kuaishouzt.com",
	"bilibili.com", "bilibili.tv", "biliapi.net", "biliapi.com",
	"biligame.com", "biligame.net", "hdslb.com",
	"bilivideo.com", "bilivideo.cn", "bilivideo.net", "acg.tv", "acgvideo.com", "szbdyd.com",
	"zhihu.com", "zhimg.com",
	"weibo.com", "weibo.cn", "sinaimg.cn", "sina.com.cn",
	"iqiyi.com", "qiyi.com", "iqiyipic.com", "qy.net", "71.am",
	"youku.com", "ykimg.com", "cibntv.net",
	"mgtv.com", "imgo.tv", "hitv.com", "hunantv.com", "douyu.com", "huya.com",
	// 音乐 / 阅读 / 社区 / 效率工具
	"kugou.com", "kuwo.cn", "ximalaya.com", "xmcdn.com",
	"qidian.com", "yuewen.com", "douban.com", "doubanio.com",
	"hupu.com", "nga.cn", "ngabbs.com", "178.com",
	"wps.cn", "wpscdn.cn", "kdocs.cn", "youdao.com", "xfyun.cn", "iflytek.com",
	// 电商 / 外卖 / 出行 / 地图 / 物流 / 票务 / 招聘
	"jd.com", "360buyimg.com", "jdcloud.com", "jdcloudstatic.com", "jcloudstatic.com", "jdcdn.com",
	"pddpic.com", "yangkeduo.com", "dewu.com", "poizon.com",
	"vip.com", "vipstatic.com", "smzdm.com", "autohome.com.cn",
	"meituan.com", "meituan.net", "dianping.com", "ele.me", "ddxq.mobi", "lkcoffee.com",
	"12306.cn", "amap.com", "autonavi.com", "gaode.com",
	"didiglobal.com", "didichuxing.com", "udache.com", "xiaojukeji.com", "hellobike.com",
	"ctrip.com", "trip.com", "qunar.com", "qunarzz.com", "umetrip.com",
	"sf-express.com", "fcbox.com", "damai.cn", "maoyan.com",
	"58.com", "58cdn.com.cn", "zhipin.com", "bosszhipin.com", "maimai.cn",
	// 银行 / 支付 / 证券（境外 IP 极易触发风控）
	"unionpay.com", "95516.com",
	"icbc.com.cn", "ccb.com", "abchina.com", "boc.cn", "bankcomm.com",
	"cmbchina.com", "psbc.com", "spdb.com.cn", "cib.com.cn", "ecitic.com",
	"pingan.com", "cmbc.com.cn", "hxb.com.cn", "cebbank.com", "cgbchina.com.cn",
	"10jqka.com.cn", "eastmoney.com", "xueqiu.com", "futunn.com",
	// 网盘 / 国内云与通用 CDN / 推送风控 SDK
	"aliyundrive.com", "alipan.com", "quark.cn", "ucweb.com",
	"baidupcs.com", "bdstatic.com", "baidubce.com", "bcebos.com", "bcelive.com", "bdurl.net",
	"qiniucdn.com", "clouddn.com", "qbox.me", "qnssl.com",
	"upyun.com", "ksyuncdn.com", "myhuaweicloud.com", "cdnhwc1.com", "cdnhwc2.com",
	"wscdns.com", "chinanetcenter.com",
	"jpush.cn", "jiguang.cn", "getui.com", "getui.net", "igexin.com",
	"umeng.com", "umengcloud.com", "umsns.com", "fengkongcloud.com", "tongdun.net",
	"speedtest.cn",
	// 网易 / 国产手机厂商系统服务、应用商店与推送（小米 / 华为 / 荣耀 / OPPO / vivo / 魅族 / 联想）
	"163.com", "126.com", "126.net", "163yun.com", "netease.com",
	"mi.com", "xiaomi.com", "miui.com", "xiaomi.net", "xiaomi.cn",
	"mi-img.com", "mifile.cn", "miwifi.com",
	"huawei.com", "hicloud.com", "vmall.com", "dbankcdn.com",
	"honor.com", "hihonor.com",
	"oppo.com", "oppomobile.com", "heytap.com", "heytapimage.com", "heytapmobi.com",
	"coloros.com", "nearme.com.cn",
	"vivo.com", "vivo.com.cn", "meizu.com", "flyme.cn", "lenovo.com.cn",
	"taptap.cn", "taptap.com",
	// 米哈游（崩坏 3 / 原神 / 星穹铁道 / 绝区零）
	//
	// 游戏客户端启动时会先连 api-sdk / sdk-static 拉服务器列表，再连游戏
	// 网关（裸 TCP/UDP，如 IP:10012 / IP:16100）。这些请求一旦从境外出口发出，
	// 米哈游风控会直接不回包，客户端只报「网络连接失败」而不给具体原因。
	"mihoyo.com", "mihoyo.net", "hoyoverse.com", "bh3.com", "yuanshen.com",
	"bhsr.com", "zenlesszonezero.com", "miyoushe.com", "hoyocdn.com",
	"hoyolab.com", "mihoyogift.com",
	// 反作弊与国内游戏厂商（库洛 / 鹰角 / 叠纸 / 莉莉丝 / 散爆 / 腾讯 / 网易 / 完美等）
	"anticheatexpert.com",
	"kurogames.com", "kurogame.com", "aki-game.com",
	"hypergryph.com", "arknights.cn", "papegames.com",
	"lilithgames.com", "lilith.com", "sunborngame.com", "yostar.cn",
	"4399.com", "4399api.com", "igamecj.com", "proximabeta.com",
	"wanmei.com", "sdo.com", "ztgame.com", "leiting.com", "xindong.com",
	"kingsoft.com", "seasungames.com", "longtugame.com",
}

var domesticSuffixSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(domesticSuffixes))
	for _, s := range domesticSuffixes {
		m[s] = struct{}{}
	}
	return m
}()

// isDomesticHost 判断目标是否应走本机直连。
//
// 优先查已热加载的开源国内域名规则库（Loyalsoldier direct-list，已合并内置名单），
// 未加载外部规则时退回内置精简名单。按点分段查哈希表（O(标签数)），小写域名零分配。
func isDomesticHost(host string) bool {
	if ext := dynamicDirectDomains.Load(); ext != nil {
		return matchesSuffixSet(host, *ext)
	}
	return matchesSuffixSet(host, domesticSuffixSet)
}

// parseDomainSuffixSet 将逗号/分号/换行分隔的用户自定义域名列表转为小写后缀集合。
func parseDomainSuffixSet(raw string) map[string]struct{} {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	if len(fields) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(strings.ToLower(f))
		f = strings.TrimPrefix(f, "*.")
		f = strings.TrimPrefix(f, ".")
		f = strings.TrimSuffix(f, ".")
		if f != "" {
			set[f] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// matchesSuffixSet 按点分段查哈希表（O(标签数)），小写域名零分配。
func matchesSuffixSet(host string, set map[string]struct{}) bool {
	if host == "" || len(set) == 0 || isNumericHost(host) {
		return false
	}
	h := strings.TrimSuffix(host, ".")
	if hasUpperASCII(h) {
		h = strings.ToLower(h)
	}
	for {
		if _, ok := set[h]; ok {
			return true
		}
		dot := strings.IndexByte(h, '.')
		if dot < 0 {
			return false
		}
		h = h[dot+1:]
	}
}

func hasUpperASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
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
