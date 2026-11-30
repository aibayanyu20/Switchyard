// Code generated from a curated Clash rule list; edit by hand only with care.

package model

// RuleLibrary (v0.11 规则库) is the built-in catalogue of inline rule sets.
// Sets are seeded once into Settings.RuleSets (the store remembers the
// highest Since it seeded, so a set the user deleted never comes back).
// They have no effect until a rule references them.
var RuleLibrary = []LibraryRuleSet{
	{Since: 1, Order: 1, Suggest: "direct", UserRuleSet: UserRuleSet{
		Name: "lib-lan", Label: "局域网与保留地址", Kind: RuleSetInline,
		Note: "建议：直连，放在最前面。.local、内网 / 运营商级 NAT / 组播地址和 AdGuard 本地域名。",
		Rules: []RuleMatch{
			{Domain: []string{"injections.adguard.org", "local.adguard.org"}, DomainSuffix: []string{"local"}},
			{IPCIDR: []string{"127.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "10.0.0.0/8", "100.64.0.0/10", "224.0.0.0/4", "fe80::/10"}},
		},
	}},
	{Since: 1, Order: 2, Suggest: "direct", UserRuleSet: UserRuleSet{
		Name: "lib-direct-custom", Label: "指定直连（个人例外）", Kind: RuleSetInline,
		Note: "建议：直连，放在最前面。几个固定 IP、网站和安全浏览检查（safebrowsing）。",
		Rules: []RuleMatch{
			{Domain: []string{"www.v2ny.com", "safebrowsing.urlsec.qq.com", "safebrowsing.googleapis.com"}},
			{IPCIDR: []string{"54.37.40.154/32", "36.138.218.153/32"}},
		},
	}},
	{Since: 1, Order: 3, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-ai", Label: "AI 服务（专线）", Kind: RuleSetInline,
		Note: "原「专线」分组。建议：走固定的美国专线节点。OpenAI、Claude、Poe、Bing、Stripe 支付、人机验证、微软登录、Datadog / Sentry 统计，以及 Anthropic 的 IP 段。",
		Rules: []RuleMatch{
			{Domain: []string{"cdn.usefathom.com", "microsoftonline.com", "bard.google.com", "openaiapi-site.azureedge.net", "servd-anthropic-website.b-cdn.net", "anthropic.com.cdn.cloudflare.net", "anthropic-com.ghost.io"}, DomainSuffix: []string{"openai.com", "challenges.cloudflare.com", "auth0.com", "chatgpt.com", "hcaptcha.com", "recaptcha.net", "sfx.ms", "microsoft.com", "oaistatic.com", "oaiusercontent.com", "ai.com", "stripe.com", "bing.com", "sentry.io", "identrust.com", "poe.com", "anthropic.com", "claude.ai", "claude.com", "clau.de", "claudemcpclient.com", "claudeusercontent.com", "statsigapi.net", "intercom.io", "intercomcdn.com"}, DomainKeyword: []string{"datadog", "sift"}},
			{IPCIDR: []string{"160.79.104.0/21", "2607:6bc0::/32"}},
		},
	}},
	{Since: 1, Order: 4, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-apple-proxy", Label: "Apple 开发者与证书（走代理）", Kind: RuleSetInline,
		Note: "建议：走代理，必须放在「Apple 与 iCloud 直连」之前，否则会被 apple.com 直连先接走。",
		Rules: []RuleMatch{
			{Domain: []string{"developer.apple.com", "ocsp.apple.com", "ocsp.comodoca.com", "ocsp.usertrust.com", "ocsp.sectigo.com", "ocsp.verisign.net", "testflight.apple.com", "sandbox.itunes.apple.com", "itunes.apple.com", "cvws.icloud-content.com"}, DomainSuffix: []string{"digicert.com", "apple-dns.net", "apps.apple.com", "blobstore.apple.com"}},
		},
	}},
	{Since: 1, Order: 5, Suggest: "direct", UserRuleSet: UserRuleSet{
		Name: "lib-apple-direct", Label: "Apple 与 iCloud 直连", Kind: RuleSetInline,
		Note: "建议：直连。apple.com、iCloud、App Store 图片和 Apple / Akamai CDN，以及 Apple 的 17.0.0.0/8。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"mzstatic.com", "icloud.com", "icloud-content.com", "me.com", "aaplimg.com", "cdn20.com", "cdn-apple.com", "akadns.net", "akamaiedge.net", "edgekey.net", "mwcloudcdn.com", "mwcname.com", "apple.com", "apple-cloudkit.com", "apple-mapkit.com"}},
			{IPCIDR: []string{"17.0.0.0/8"}},
		},
	}},
	{Since: 1, Order: 6, Suggest: "direct", UserRuleSet: UserRuleSet{
		Name: "lib-cn-direct", Label: "国内常用网站直连", Kind: RuleSetInline,
		Note: "建议：直连。淘宝、京东、B 站、腾讯、网易、知乎、Office 等国内常用网站和 CDN。",
		Rules: []RuleMatch{
			{Domain: []string{"cdn.hockeyapp.net"}, DomainSuffix: []string{"126.com", "126.net", "127.net", "163.com", "360buyimg.com", "36kr.com", "acfun.tv", "air-matters.com", "aixifan.com", "amap.com", "autonavi.com", "bdimg.com", "bdstatic.com", "bilibili.com", "bilivideo.com", "caiyunapp.com", "clouddn.com", "cnbeta.com", "cnbetacdn.com", "cootekservice.com", "csdn.net", "ctrip.com", "dgtle.com", "dianping.com", "douban.com", "doubanio.com", "duokan.com", "easou.com", "ele.me", "feng.com", "fir.im", "frdic.com", "g-cores.com", "godic.net", "gtimg.com", "hongxiu.com", "hxcdn.net", "iciba.com", "ifeng.com", "ifengimg.com", "ipip.net", "iqiyi.com", "jd.com", "jianshu.com", "knewone.com", "le.com", "lecloud.com", "lemicp.com", "licdn.com", "luoo.net", "meituan.com", "meituan.net", "mi.com", "miaopai.com", "microsoftonline.com", "miui.com", "miwifi.com", "mob.com", "netease.com", "office.com", "office365.com", "oschina.net", "ppsimg.com", "pstatp.com", "qcloud.com", "qdaily.com", "qdmm.com", "qhimg.com", "qhres.com", "qidian.com", "qihucdn.com", "qiniu.com", "qiniucdn.com", "qiyipic.com", "qq.com", "qqurl.com", "rarbg.to", "ruguoapp.com", "segmentfault.com", "sinaapp.com", "smzdm.com", "snapdrop.net", "sogou.com", "sogoucdn.com", "sohu.com", "soku.com", "speedtest.net", "sspai.com", "suning.com", "tencent.com", "tenpay.com", "tianyancha.com", "tmall.com", "tudou.com", "umetrip.com", "upaiyun.com", "upyun.com", "veryzhun.com", "weather.com", "weibo.com", "xiami.com", "xiami.net", "xiaomicp.com", "ximalaya.com", "xmcdn.com", "xunlei.com", "yhd.com", "yihaodianimg.com", "yinxiang.com", "ykimg.com", "youdao.com", "youku.com", "zealer.com", "zhihu.com", "zhimg.com", "zimuzu.tv", "zoho.com"}, DomainKeyword: []string{"alicdn", "alipay", "taobao", "baidu", "officecdn"}},
		},
	}},
	{Since: 1, Order: 7, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-proxy-key", Label: "海外主要服务（走代理）", Kind: RuleSetInline,
		Note: "原「小小」分组的前半部分。建议：走代理，放在「广告与跟踪拦截」之前。Google / YouTube / Gmail / Twitter / Facebook / Instagram / Amazon / Dropbox / WhatsApp 关键字，以及 Discord、npm、linux.do。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"npmjs.com", "discord.com", "linux.do", "xn--ngstr-lra8j.com", "fb.me", "fbcdn.net", "twimg.com", "youtu.be"}, DomainKeyword: []string{"amazon", "google", "gmail", "youtube", "facebook", "twitter", "instagram", "dropbox", "blogspot", "whatsapp"}},
		},
	}},
	{Since: 1, Order: 8, Suggest: "block", UserRuleSet: UserRuleSet{
		Name: "lib-ads", Label: "广告与跟踪拦截", Kind: RuleSetInline,
		Note: "建议：拦截，放在「海外主要服务」之后。注意含关键字 usage、openx 等，会拦截所有带这些词的域名，误拦时去掉这一条。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"appsflyer.com", "doubleclick.net", "mmstat.com", "vungle.com"}, DomainKeyword: []string{"admarvel", "admaster", "adsage", "adsmogo", "adsrvmedia", "adwords", "adservice", "domob", "duomeng", "dwtrack", "guanggao", "lianmeng", "mopub", "omgmta", "openx", "partnerad", "pingfore", "supersonicads", "uedas", "umeng", "usage", "wlmonitor", "zjtoolbar"}},
		},
	}},
	{Since: 1, Order: 9, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-proxy", Label: "海外常用网站（走代理）", Kind: RuleSetInline,
		Note: "原「小小」分组的后半部分。建议：走代理。GitHub、Cloudflare、Wikipedia、Spotify 等常见海外网站和 CDN。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"9to5mac.com", "abpchina.org", "adblockplus.org", "adobe.com", "akamaized.net", "alfredapp.com", "amplitude.com", "ampproject.org", "android.com", "angularjs.org", "aolcdn.com", "apkpure.com", "appledaily.com", "appshopper.com", "appspot.com", "arcgis.com", "archive.org", "armorgames.com", "aspnetcdn.com", "att.com", "awsstatic.com", "azureedge.net", "azurewebsites.net", "bintray.com", "bit.com", "bit.ly", "bitbucket.org", "bjango.com", "bkrtx.com", "blog.com", "blogcdn.com", "blogger.com", "blogsmithmedia.com", "blogspot.com", "blogspot.hk", "bloomberg.com", "box.com", "box.net", "cachefly.net", "chromium.org", "cl.ly", "cloudflare.com", "cloudfront.net", "cloudmagic.com", "cmail19.com", "cnet.com", "cocoapods.org", "comodoca.com", "crashlytics.com", "culturedcode.com", "d.pr", "danilo.to", "dayone.me", "db.tt", "deskconnect.com", "disq.us", "disqus.com", "disquscdn.com", "dnsimple.com", "docker.com", "dribbble.com", "droplr.com", "duckduckgo.com", "dueapp.com", "dytt8.net", "edgecastcdn.net", "edgesuite.net", "engadget.com", "entrust.net", "eurekavpt.com", "evernote.com", "fabric.io", "fast.com", "fastly.net", "fc2.com", "feedburner.com", "feedly.com", "feedsportal.com", "fiftythree.com", "firebaseio.com", "flexibits.com", "flickr.com", "flipboard.com", "g.co", "gabia.net", "geni.us", "gfx.ms", "ggpht.com", "ghostnoteapp.com", "git.io", "globalsign.com", "gmodules.com", "godaddy.com", "golang.org", "gongm.in", "goo.gl", "goodreaders.com", "goodreads.com", "gravatar.com", "gstatic.com", "gvt0.com", "hockeyapp.net", "hotmail.com", "icons8.com", "ifixit.com", "ift.tt", "ifttt.com", "iherb.com", "imageshack.us", "img.ly", "imgur.com", "imore.com", "instapaper.com", "ipn.li", "is.gd", "issuu.com", "itgonglun.com", "itun.es", "ixquick.com", "j.mp", "js.revsci.net", "jshint.com", "jtvnw.net", "justgetflux.com", "kat.cr", "klip.me", "libsyn.com", "linkedin.com", "line-apps.com", "linode.com", "lithium.com", "littlehj.com", "live.com", "live.net", "livefilestore.com", "llnwd.net", "macid.co", "macromedia.com", "macrumors.com", "mashable.com", "mathjax.org", "medium.com", "mega.co.nz", "mega.nz", "megaupload.com", "microsofttranslator.com", "mindnode.com", "mobile01.com", "modmyi.com", "msedge.net", "myfontastic.com", "name.com", "nextmedia.com", "nsstatic.net", "nssurge.com", "nyt.com", "nytimes.com", "omnigroup.com", "onedrive.com", "onenote.com", "ooyala.com", "openvpn.net", "openwrt.org", "orkut.com", "osxdaily.com", "outlook.com", "ow.ly", "paddleapi.com", "parallels.com", "parse.com", "pdfexpert.com", "periscope.tv", "pinboard.in", "pinterest.com", "pixelmator.com", "pixiv.net", "playpcesor.com", "playstation.com", "playstation.com.hk", "playstation.net", "playstationnetwork.com", "pushwoosh.com", "rime.im", "servebom.com", "shadowsocks.org", "sharethis.com", "shazam.com", "skype.com", "smartdnsproxy.com", "smartmailcloud.com", "sndcdn.com", "sony.com", "soundcloud.com", "sourceforge.net", "spotify.com", "squarespace.com", "sstatic.net", "st.luluku.pw", "stackoverflow.com", "startpage.com", "staticflickr.com", "steamcommunity.com", "symauth.com", "symcb.com", "symcd.com", "tapbots.com", "tapbots.net", "tdesktop.com", "techcrunch.com", "techsmith.com", "thepiratebay.org", "theverge.com", "time.com", "timeinc.net", "tiny.cc", "tinypic.com", "tmblr.co", "todoist.com", "trello.com", "trustasiassl.com", "tumblr.co", "tumblr.com", "tweetdeck.com", "tweetmarker.net", "twitch.tv", "txmblr.com", "typekit.net", "ubertags.com", "ublock.org", "ubnt.com", "ulyssesapp.com", "urchin.com", "usertrust.com", "v.gd", "v2ex.com", "vimeo.com", "vimeocdn.com", "vine.co", "vivaldi.com", "vox-cdn.com", "vsco.co", "vultr.com", "w.org", "w3schools.com", "webtype.com", "wikiwand.com", "wikileaks.org", "wikimedia.org", "wikipedia.com", "wikipedia.org", "windows.com", "windows.net", "wire.com", "wordpress.com", "workflowy.com", "wp.com", "wsj.com", "wsj.net", "xda-developers.com", "xeeno.com", "xiti.com", "yahoo.com", "yimg.com", "ying.com", "yoyo.org", "ytimg.com"}, DomainKeyword: []string{"github"}},
		},
	}},
	{Since: 1, Order: 10, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-telegram", Label: "Telegram", Kind: RuleSetInline,
		Note: "建议：走代理。Telegram 的域名和服务器 IP 段。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"telegra.ph", "telegram.org"}},
			{IPCIDR: []string{"91.108.4.0/22", "91.108.8.0/21", "91.108.16.0/22", "91.108.56.0/22", "149.154.160.0/20", "2001:67c:4e8::/48", "2001:b28:f23d::/48", "2001:b28:f23f::/48"}},
		},
	}},
	{Since: 1, Order: 11, Suggest: "proxy", UserRuleSet: UserRuleSet{
		Name: "lib-google-cn", Label: "Google 国内 IP（走代理）", Kind: RuleSetInline,
		Note: "建议：走代理。Google 在国内的服务 IP（services.googleapis.cn 等会解析到这些地址）。",
		Rules: []RuleMatch{
			{IPCIDR: []string{"120.232.181.162/32", "120.241.147.226/32", "120.253.253.226/32", "120.253.255.162/32", "120.253.255.34/32", "120.253.255.98/32", "180.163.150.162/32", "180.163.150.34/32", "180.163.151.162/32", "180.163.151.34/32", "203.208.39.0/24", "203.208.40.0/24", "203.208.41.0/24", "203.208.43.0/24", "203.208.50.0/24", "220.181.174.162/32", "220.181.174.226/32", "220.181.174.34/32"}},
		},
	}},
	{Since: 1, Order: 12, Suggest: "direct", UserRuleSet: UserRuleSet{
		Name: "lib-cn-tld", Label: "国内域名后缀 .cn", Kind: RuleSetInline,
		Note: "建议：直连，放在「海外常用网站」之后（google.cn 等应先被上面的规则接走）。所有 .cn 域名和带 -cn 的域名。",
		Rules: []RuleMatch{
			{DomainSuffix: []string{"cn"}, DomainKeyword: []string{"-cn"}},
		},
	}},
}
