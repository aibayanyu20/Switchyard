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
				"local", "lan", "internal", "msftconnecttest.com", "msftncsi.com",
				"shanghaidisneyresort.com", "e.qq.com", "ad.qq.com", "ad.toutiao.com", "e.kuaishou.com",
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
			},
			Domain: []string{
				"accounts.spacex.ai", "anthropic.com.cdn.cloudflare.net", "anthropic-com.ghost.io", "cdn.openaimerge.com", "anysphere-binaries.s3.us-east-1.amazonaws.com",
				"agent-stores.s3.us-east-1.amazonaws.com", "agent-stores.s3.amazonaws.com", "cursor.blob.core.windows.net", "apple-relay.apple.com", "apple-relay.cloudflare.com",
				"apple-relay.fastly-edge.com", "apple-relay.mask.apple-dns.net", "production-copilot-host.webpubsub.azure.com", "production-copilot-host-centralus.webpubsub.azure.com", "production-copilot-host-centralus-02.webpubsub.azure.com",
				"production-copilot-host-eastasia.webpubsub.azure.com", "production-copilot-host-austriaeast.webpubsub.azure.com", "production-copilot-host-westus3.webpubsub.azure.com",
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
		Desc:    "YouTube、Netflix、Disney+、Spotify、HBO、Twitch、Prime Video、Apple TV+ 等。",
		Geosite: []string{"youtube", "netflix", "disney", "spotify", "hbo", "twitch", "primevideo", "apple-tvplus", "bahamut", "vimeo", "soundcloud"},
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
		Name: "builtin-cn", Label: "国内网站与游戏下载", Suggest: "direct",
		Desc:    "国内网站和国内 AI，加上 Steam 等游戏下载和 Windows 更新。",
		Geosite: []string{"cn", "category-game-platforms-download"},
		Own: RuleMatch{
			DomainSuffix: []string{
				"cn", "steamcontent.com", "dashscope.aliyuncs.com", "didiglobal.com", "lakala.com",
				"windowsupdate.com", "update.microsoft.com", "delivery.mp.microsoft.com", "do.dsp.mp.microsoft.com", "definitionupdates.microsoft.com",
			},
		},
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
			},
			Domain: []string{
				"finance.yahoo.com", "query1.finance.yahoo.com", "query2.finance.yahoo.com",
			},
		},
	},
	{
		Name: "builtin-social", Label: "社交通讯", Suggest: "proxy",
		Desc:    "Telegram、X、Instagram、Facebook、WhatsApp、Discord、TikTok、Reddit 等。",
		Geosite: []string{"category-social-media-!cn", "category-communication", "tiktok", "reddit", "pinterest"},
		IPCIDR: []string{
			"91.108.4.0/22", "91.108.8.0/21", "91.108.16.0/22", "91.108.56.0/22", "149.154.160.0/20",
			"2001:67c:4e8::/48", "2001:b28:f23d::/48", "2001:b28:f23f::/48",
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
	},
	{
		Name: "builtin-microsoft", Label: "微软", Suggest: "proxy",
		Desc:    "微软官网、登录、Office、OneDrive、必应。",
		Geosite: []string{"microsoft"},
	},
	{
		Name: "builtin-apple", Label: "苹果", Suggest: "direct",
		Desc:    "iCloud、App Store、系统更新和推送。",
		Geosite: []string{"apple"},
		IPCIDR: []string{
			"17.0.0.0/8",
		},
	},
	{
		Name: "builtin-games", Label: "游戏", Suggest: "proxy",
		Desc:    "Steam 商店、Epic、PlayStation、Xbox、任天堂等。",
		Geosite: []string{"category-games-!cn"},
	},
}
