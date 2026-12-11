package model

// Catalog (规则库) is the one built-in catalogue of site categories. Every
// category is made of SagerNet geosite lists (bundled in the binary and
// refreshed in the background, see internal/rulelists) plus a few entries of
// our own for what those lists miss.
//
// ORDER MATTERS, the first match wins: ai / ai-support before ads (the ads
// list blocks Sentry), streaming before google (google contains YouTube),
// google before cn (cn contains ~90 Google hosts), cn before the rest (it
// takes their China CDN hosts), finance after cn (mainland bank sites stay
// direct) and before microsoft (github.io). An own entry belongs to ONE category, and
// own entries are plain domains / IP ranges only: the Shadowrocket and
// Quantumult X lists cannot carry regexes, ports or nested conditions.
var Catalog = []CatalogSet{
	{
		Name: "builtin-lan", Label: "局域网与固定直连", Suggest: "direct",
		Desc:    "内网地址、本机域名和系统联网检测，不走代理。",
		Geosite: []string{"private"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"local", "lan", "internal", "intranet", "msftconnecttest.com", "msftncsi.com",
				"shanghaidisneyresort.com", "universalbeijingresort.com", "tvbc.com.cn", "localbattle.net", "e.qq.com", "ad.qq.com", "ad.toutiao.com", "e.kuaishou.com",
			},
			Domain: []string{
				"connectivitycheck.gstatic.com",
			},
		},
		IPCIDR: []string{
			"127.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "10.0.0.0/8", "100.64.0.0/10",
			"224.0.0.0/4", "fe80::/10", "169.254.0.0/16", "fc00::/7",
		},
	},
	{
		Name: "builtin-ai", Label: "AI 服务", Suggest: "ai",
		Desc:    "ChatGPT、Claude、Gemini、Grok、Copilot、Perplexity、Cursor、Midjourney、Hugging Face 等国外 AI。",
		Geosite: []string{"category-ai-!cn"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"ai.com", "spacexsi.com", "grokusercontent.com", "suno.com", "suno.ai",
				"udio.com", "runwayml.com", "runway.com", "pika.art", "lumalabs.ai",
				"heygen.com", "ideogram.ai", "leonardo.ai", "krea.ai", "recraft.ai",
				"stability.ai", "civitai.com", "cartesia.ai", "deepgram.com", "assemblyai.com",
				"character.ai", "genspark.ai", "you.com", "lmarena.ai", "gamma.app",
				"replicate.com", "replicate.delivery", "together.ai", "together.xyz", "fireworks.ai",
				"fal.ai", "fal.run", "fal.media", "deepinfra.com", "bfl.ai",
				"jina.ai", "tavily.com", "exa.ai", "github.ai", "lovable.dev",
				"v0.app", "v0.dev", "bolt.new", "replit.com", "warp.dev",
				"ampcode.com", "augmentcode.com", "factory.ai", "factory.com", "cognition.ai",
				"cognition.com", "aiplatform.googleapis.com",
				"zed.dev", "pi.ai", "inflection.ai", "phind.com", "tabnine.com",
				"cody.dev", "ampworkers.com", "continue.dev", "kilo.ai", "novita.ai",
				"livekit.cloud", "synthesia.io", "descript.com", "otter.ai", "repl.co",
				"replit.dev", "replit.app", "modelcontextprotocol.io", "atmeta.com",
			},
			Domain: []string{
				"accounts.spacex.ai", "anthropic.com.cdn.cloudflare.net", "anthropic-com.ghost.io", "cdn.openaimerge.com", "anysphere-binaries.s3.us-east-1.amazonaws.com",
				"agent-stores.s3.us-east-1.amazonaws.com", "agent-stores.s3.amazonaws.com", "cursor.blob.core.windows.net", "apple-relay.apple.com", "apple-relay.cloudflare.com",
				"apple-relay.fastly-edge.com", "apple-relay.mask.apple-dns.net", "production-copilot-host.webpubsub.azure.com", "production-copilot-host-centralus.webpubsub.azure.com", "production-copilot-host-centralus-02.webpubsub.azure.com",
				"production-copilot-host-eastasia.webpubsub.azure.com", "production-copilot-host-austriaeast.webpubsub.azure.com", "production-copilot-host-westus3.webpubsub.azure.com",
				"firefly.adobe.com", "firefly.adobe.io", "q.us-east-1.amazonaws.com", "q.eu-central-1.amazonaws.com", "cp4.cloudflare.com",
				"antigravity.google.com", "webchannel-robinfrontend-pa.googleapis.com", "optimizationguide-pa.googleapis.com", "trae-api-sg.mchost.guru",
			},
			DomainKeyword: []string{
				"-aiplatform.googleapis.com",
			},
		},
		IPCIDR: []string{
			"160.79.104.0/21", "2607:6bc0::/32",
		},
	},
	{
		Name: "builtin-ai-support", Label: "AI 登录与验证", Suggest: "ai",
		Desc:    "AI 网站登录、付款和人机验证用到的服务：Cloudflare 验证、hCaptcha、Stripe、Auth0、WorkOS 等。",
		Geosite: []string{"hcaptcha", "stripe", "sentry", "intercom"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"challenges.cloudflare.com", "auth0.com", "workos.com", "workoscdn.com", "arkoselabs.com",
				"funcaptcha.com", "statsig.com", "statsigcdn.com", "statsigapi.net", "featuregates.org",
				"featureassets.org", "prodregistryv2.org", "browser-intake-datadoghq.com", "browser-intake-us5-datadoghq.com",
			},
			Domain: []string{
				"workos.imgix.net",
			},
		},
	},
	{
		Name: "builtin-ads", Label: "广告与跟踪", Suggest: "block",
		Desc:    "常见的广告和跟踪域名。",
		Geosite: []string{"category-ads-all"},
	},
	{
		Name: "builtin-streaming", Label: "流媒体", Suggest: "proxy",
		Desc: "YouTube、Netflix、Disney+、Spotify、HBO、Twitch、DAZN、Abema、Viu、TVB、BBC、Crunchyroll 等。",
		Geosite: []string{"youtube", "netflix", "disney", "spotify", "hbo", "twitch", "primevideo", "apple-tvplus", "bahamut", "vimeo", "soundcloud",
			"abema", "bbc", "catchplay", "cbs", "dailymotion",
			"dazn", "deezer", "discoveryplus", "hamivideo", "kkbox",
			"kktv", "litv", "mubi", "mytvsuper", "nbcuniversal",
			"niconico", "now", "plutotv", "radiko", "tidal",
			"tubi", "tvb", "tver", "unext", "viu",
		},
		Own: RuleMatch{
			DomainSuffix: []string{
				"crunchyroll.com", "itv.com", "itvstatic.com", "channel4.com", "c4assets.com",
				"channel5.com", "my5.tv", "joox.com", "pandora.com", "qobuz.com",
				"happyon.jp", "hjholdings.jp", "4gtv.tv", "bilibili.tv", "biliintl.com",
				"iq.com", "wetv.vip", "wetvinfo.com",
			},
		},
	},
	{
		Name: "builtin-google", Label: "Google", Suggest: "ai",
		Desc:    "搜索、账号登录、Gmail、云盘、应用商店等（YouTube 在流媒体里，Gemini 在 AI 服务里）。",
		Geosite: []string{"google"},
		IPCIDR: []string{
			"120.232.181.162/32", "120.241.147.226/32", "120.253.253.226/32", "120.253.255.162/32", "120.253.255.34/32",
			"120.253.255.98/32", "180.163.150.162/32", "180.163.150.34/32", "180.163.151.162/32", "180.163.151.34/32",
			"203.208.39.0/24", "203.208.40.0/24", "203.208.41.0/24", "203.208.43.0/24", "203.208.50.0/24",
			"220.181.174.162/32", "220.181.174.226/32", "220.181.174.34/32",
		},
	},
	{
		// before cn and apple: both have push hosts, apple all of 17.0.0.0/8
		Name: "builtin-apple-push", Label: "苹果推送通知", Suggest: "direct", Optional: true,
		Desc: "iPhone、iPad 的消息通知。平时直连就好；如果收不到 X、Telegram 这类国外应用的通知，再给它选一个稳定的代理出口（这个出口断了，所有通知都会停）。",
		Own: RuleMatch{
			DomainSuffix: []string{
				"push.apple.com", "push-apple.com.akadns.net", "courier-push-apple.com.akadns.net",
			},
		},
		// https://support.apple.com/102266
		IPCIDR: []string{
			"17.249.0.0/16", "17.252.0.0/16", "17.57.144.0/22", "17.188.128.0/18", "17.188.20.0/23",
			"2620:149:a44::/48", "2403:300:a42::/48", "2403:300:a51::/48", "2a01:b740:a42::/48",
		},
	},
	{
		Name: "builtin-cn", Label: "国内网站与游戏下载", Suggest: "direct",
		Desc:    "国内网站和国内 AI，加上 Steam 等游戏下载、Windows 更新、网络对时和群晖、威联通。",
		Geosite: []string{"cn", "category-game-platforms-download", "synology", "qnap"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"cn", "steamcontent.com", "dashscope.aliyuncs.com", "didiglobal.com", "lakala.com",
				"windowsupdate.com", "update.microsoft.com", "delivery.mp.microsoft.com", "do.dsp.mp.microsoft.com", "definitionupdates.microsoft.com",
				"cm.steampowered.com", "steamserver.net", "packagespc.xboxlive.com", "download.xbox.com", "blzddist2-a.akamaihd.net",
				"blzddist3-a.akamaihd.net", "pool.ntp.org", "time.windows.com", "time.nist.gov", "time.cloudflare.com",
				"ntp.ubuntu.com",
				"cn-shenzhen.aliyuncs.com", "cn-qingdao.aliyuncs.com", "cn-zhangjiakou.aliyuncs.com", "cn-huhehaote.aliyuncs.com", "cn-heyuan.aliyuncs.com",
				"cn-wulanchabu.aliyuncs.com", "cn-nanjing.aliyuncs.com", "cn-fuzhou.aliyuncs.com", "oss-cn-fuzhou.aliyuncs.com", "sts.aliyuncs.com",
				"ecs.aliyuncs.com", "vpc.aliyuncs.com", "rds.aliyuncs.com", "slb.aliyuncs.com", "vod.aliyuncs.com",
				"dysmsapi.aliyuncs.com", "location.aliyuncs.com", "cdn.aliyuncs.com", "dcdn.aliyuncs.com", "alidns.aliyuncs.com",
				"domain.aliyuncs.com", "cas.aliyuncs.com", "dm.aliyuncs.com", "live.aliyuncs.com", "ros.aliyuncs.com",
				"cloudauth.aliyuncs.com", "business.aliyuncs.com", "oss-accelerate.aliyuncs.com",
				"htsc.com", "zhangle.com", "citicsinfo.com", "citics.com", "gtht.com",
				"czbank.com", "qdccb.com", "cqcbank.com", "bankofshanghai.com", "cgbchina.com",
				"bjrcb.com", "allinpay.com", "99bill.com", "wechatpay.com", "wechatlegal.net",
				"12306.com", "kwai.net",
			},
		},
	},
	{
		Name: "builtin-bt", Label: "BT 与 PT 网站", Suggest: "direct", Optional: true,
		Desc:    "PT 站和 BT 下载用到的 Tracker 服务器。走代理时别人可能连不上你，PT 站也可能处罚账号。下载流量本身不归这一类；个别国外站点直连打不开，可以改走代理。",
		Geosite: []string{"category-public-tracker", "category-pt"},
		// blocked in China: they only work through the default exit
		Drop: []string{
			"avistaz.to", "chdbits.co", "hdbits.org", "dmhy.org", "torrentleech.org",
			"bt1.archive.org", "bt2.archive.org", "tracker.pussytorrents.org", "anirena.com", "mvgroup.org",
		},
	},
	{
		Name: "builtin-speedtest", Label: "网络测速", Suggest: "direct", Optional: true,
		Desc:    "Speedtest 等测速网站。直连测的是家里的宽带，也不耗节点流量；想测某个节点，就把出口改成它。",
		Geosite: []string{"category-speedtest"},
	},
	{
		// not "ai": exchanges block whole countries, often the one an AI exit is in
		Name: "builtin-finance", Label: "金融与加密货币", Suggest: "proxy",
		Desc:    "币安、OKX、Bybit、Coinbase、链上钱包、TradingView、PayPal、Wise、盈透、富途等。建议固定一个出口；币安、OKX 等不向美国 IP 提供服务，别选美国节点。",
		Geosite: []string{"category-cryptocurrency", "category-finance", "paypal"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"upbit.com", "bithumb.com", "solscan.io", "bscscan.com", "tronscan.org",
				"tronscan.io", "trongrid.io", "phantom.app", "phantom.com", "ledger.com",
				"jup.ag", "raydium.io", "dexscreener.com", "alchemy.com", "circle.com",
				"tether.to", "robinhood.com", "webull.com", "fidelity.com", "tigerbrokers.com",
				"investing.com", "revolut.com", "payoneer.com", "airwallex.com",
				"tronlink.org", "backpack.exchange", "backpack.app", "bitmart.com", "coinex.com",
				"lbank.com", "phemex.com", "bitunix.com", "blofin.com", "bybit.eu",
				"bybit.tr", "bybit.kz", "kucoin.eu", "hotcoin.com", "rabby.io",
				"safe.global", "zerion.io", "solflare.com", "tonkeeper.com", "exodus.com",
				"token.im", "tokenpocket.pro", "basescan.org", "arbiscan.io", "polygonscan.com",
				"defillama.com", "dextools.io", "solana.com", "futu.com", "futu.hk",
				"fututrustee.com", "moomoo.com.hk", "tigerfintech.com", "tigerbrokers.net", "tigersecurities.com",
				"trading212.com", "remitly.com", "monzo.com",
				"futuhongkong.com", "moomoobull.com", "tigerbrokers.com.hk", "tigerbrokers.nz", "tigrdw.com",
				"tradeup.com", "snowball-x.com", "snbsecurities.com",
			},
			Domain: []string{
				"finance.yahoo.com", "query1.finance.yahoo.com", "query2.finance.yahoo.com",
			},
		},
	},
	{
		Name: "builtin-social", Label: "社交通讯", Suggest: "proxy",
		Desc:    "Telegram、X、Instagram、Facebook、WhatsApp、Discord、TikTok、Reddit、Zoom、KakaoTalk 等。",
		Geosite: []string{"category-social-media-!cn", "category-communication", "tiktok", "reddit", "pinterest", "kakao", "snap", "zoom", "oculus"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"meta.com", "byteoversea.com", "byteoversea.net", "ibytedtos.com", "ibyteimg.com",
				"byteglb.com", "byteintlapi.com", "ipstatp.com", "sgpstatp.com", "capcut.com",
				"capcutcdn-us.com", "lemon8-app.com", "legra.ph", "whatsapp.biz", "instagr.am",
			},
		},
		// Telegram: https://core.telegram.org/resources/cidr.txt, plus
		// 95.161.64.0/20 that its AS62041 announces
		IPCIDR: []string{
			"91.105.192.0/23", "91.108.4.0/22", "91.108.8.0/21", "91.108.16.0/21", "91.108.56.0/22",
			"95.161.64.0/20", "149.154.160.0/20", "185.76.151.0/24",
			"2001:67c:4e8::/48", "2001:b28:f23c::/48", "2001:b28:f23d::/48", "2001:b28:f23f::/48", "2a0a:f280::/32",
		},
	},
	{
		Name: "builtin-dev", Label: "开发工具", Suggest: "proxy",
		Desc:    "GitHub、Docker、npm、PyPI、Go 等。",
		Geosite: []string{"github", "category-dev", "category-container"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"testflight.apple.com",
			},
		},
		// iCloud sync (https://support.apple.com/101555), not a developer site
		Drop: []string{"apple-cloudkit.com"},
	},
	{
		Name: "builtin-games", Label: "游戏", Suggest: "proxy",
		Desc:    "Steam 商店、Epic、PlayStation、Xbox、任天堂、Minecraft 等（Xbox 登录的一部分在微软里）。",
		Geosite: []string{"category-games-!cn"},
	},
	{
		Name: "builtin-microsoft", Label: "微软", Suggest: "proxy",
		Desc:    "微软官网、登录、Office、OneDrive、必应。",
		Geosite: []string{"microsoft"},
	},
	{
		Name: "builtin-apple", Label: "苹果", Suggest: "direct",
		Desc:    "iCloud、App Store 和系统更新。",
		Geosite: []string{"apple"},
		IPCIDR: []string{
			"17.0.0.0/8",
		},
	},
	{
		// last: here it only sees names no other category took
		Name: "builtin-cn-more", Label: "更多国内网站", Suggest: "direct", Large: true,
		Desc:   "约 10 万个不太常见的国内网站，放在最后兜底。按域名的国内解析收录，少数网站的服务器在国外，也会直连。Shadowrocket 和 Quantumult X 的订阅不带这一类。",
		Lists:  []string{"list-china-domains"},
		Except: []string{"geolocation-!cn"},
		Drop: []string{
			// blocked in China
			"as.mr", "bilinovel.com", "chinamule.com", "furrybar.com", "hechaji.com",
			"heyuedi.com", "ldplayer.net", "liuxiaotong.com", "opus-gaming.com", "powercx.com",
			"zhijianfengyi.com", "00shu.com", "17xsj.com", "22n.com", "23wx.cc",
			"2kxs.org", "5684t.net", "58coin.com", "9966.com", "a6api.com",
			"ag8.com", "ausaview.com", "biquw.com", "china95.net", "dytt789.com",
			"dytt89.com", "gaze.run", "gf.app", "hao5.net", "huobi.io",
			"jinlianchu.com", "keyfc.net", "mcmssc.com", "mdex.com", "mp4ba.com",
			"naixi.net", "netbirds.com", "nt.app", "nvpuse.com", "nvpuwo.com",
			"piaohua.com", "snappea.com", "tushu007.com", "uedbet.bet", "weilaitianwang.com",
			"wenxuedu.com", "wujie.net", "xb.app", "xbiquke.com", "xiaoshuowu.com",
			"xyusk.com", "ybvip.com", "yide.com", "yiruan.la", "yunxs.com",
			"zhonghuadiancang.com", "zzzzzz.me", "1766bbs.com", "aoc.com", "biqige.cc",
			"bqg5555.cc", "bytesim.com", "dalipan.com", "jrjr.com", "orsoon.com",
			"thanju.com", "updf.com", "xueshu5.com",
			// shared name spaces, foreign sites and the overseas side of Chinese brands
			"zone.id", "cn.net", "kiwifarms.st", "snapp.ir", "snapp.taxi",
			"snapp.site", "snappmaps.ir", "ford.com", "airasia.com", "myip.la",
			"rednote.com", "rednotecdn.com", "coinall.ltd", "coinall.live", "kurogame-service.com",
			"kurogame.net", "kurogames.net", "aki-game.net", "aki-game2.net", "gryphline.com",
			"gryphline.net", "hg-cdn.com", "skport.com", "tencentgames.com", "levelinfinite.com",
			"nikke-en.com",
		},
	},
}

// ListSources are the bundled lists that do not come from SagerNet.
var ListSources = map[string]ListSource{
	"list-china-domains": { // WTFPL
		URL:    "https://raw.githubusercontent.com/felixonmars/dnsmasq-china-list/master/accelerated-domains.china.conf",
		Format: "dnsmasq", Credit: "felixonmars/dnsmasq-china-list",
	},
}

// GeoIPExtra are ranges a bundled geoip list misses: the mainland part of
// Aliyun's 8.128.0.0/10 and three carrier blocks (gaoyifan/china-operator-ip).
var GeoIPExtra = map[string][]string{
	"cn": {
		"8.128.4.0/22", "8.128.32.0/19", "8.128.64.0/19", "8.128.96.0/20", "8.129.0.0/16", "8.130.0.0/15",
		"8.132.0.0/14", "8.136.0.0/13", "8.144.0.0/14", "8.148.0.0/19", "8.148.36.0/23", "8.148.38.0/24",
		"8.148.64.0/18", "8.148.128.0/17", "8.149.0.0/16", "8.150.0.0/19", "8.150.32.0/21", "8.150.64.0/23",
		"8.152.0.0/13", "8.160.0.0/15", "8.162.0.0/17", "8.163.0.0/16", "8.164.0.0/14", "8.168.0.0/14",
		"8.176.0.0/17", "8.176.128.0/19", "117.134.232.0/21", "117.134.240.0/20", "161.163.0.0/21",
	},
}
