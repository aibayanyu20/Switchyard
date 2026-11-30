#!/usr/bin/env python3
"""Generate internal/model/rulelib_data.go (规则库) from a Clash rule list.

Usage: python3 scripts/gen-rulelib.py internal/compiler/testdata/rulelib-source-clash.txt internal/model/rulelib_data.go && gofmt -w internal/model

Sets are assigned by segment of the original list (its purpose), duplicates
are resolved with Clash first-match semantics (a later identical rule is
dead), and entries already covered inside the same set are dropped.
"""
import sys

src, out = sys.argv[1], sys.argv[2]
lines = [l.strip() for l in open(src, encoding='utf-8') if l.strip()]

GOOGLE_CN_PREFIX = ('120.', '180.163.', '203.208.', '220.181.')
APPLE_PROXY = {'developer.apple.com', 'digicert.com', 'ocsp.apple.com', 'ocsp.comodoca.com', 'ocsp.usertrust.com',
               'ocsp.sectigo.com', 'ocsp.verisign.net', 'apple-dns.net', 'testflight.apple.com',
               'sandbox.itunes.apple.com', 'itunes.apple.com', 'apps.apple.com', 'blobstore.apple.com',
               'cvws.icloud-content.com'}
APPLE_DIRECT_FIRST, APPLE_DIRECT_LAST = 'mzstatic.com', 'apple-mapkit.com'
CN_FIRST, CN_LAST = '126.com', 'zoho.com'
CUSTOM_DIRECT = {'54.37.40.154/32', '36.138.218.153/32', 'www.v2ny.com', 'safebrowsing.urlsec.qq.com', 'safebrowsing.googleapis.com'}
LAN = {'injections.adguard.org', 'local.adguard.org', 'local', '127.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16',
       '10.0.0.0/8', '100.64.0.0/10', '224.0.0.0/4', 'fe80::/10'}
TELEGRAM_DOMAINS = {'telegra.ph', 'telegram.org'}

skipped = []
seen = set()
sets = {}  # name -> list of (kind, value)
state = {'apple_direct': False, 'cn': False, 'reject_seen': False}


def put(name, kind, value):
    key = (kind, value)
    if key in seen:
        skipped.append(f'dead duplicate (earlier rule wins): {kind},{value} -> {name}')
        return
    seen.add(key)
    sets.setdefault(name, []).append((kind, value))


for l in lines:
    parts = l.split(',')
    typ, val, target = parts[0], (parts[1] if len(parts) > 1 else ''), (parts[2] if len(parts) > 2 else '')
    if typ in ('MATCH', 'GEOIP', 'IP-ASN'):
        skipped.append(f'not representable as a rule-set entry: {l}')
        continue
    kind = {'DOMAIN': 'domain', 'DOMAIN-SUFFIX': 'suffix', 'DOMAIN-KEYWORD': 'keyword', 'IP-CIDR': 'ip', 'IP-CIDR6': 'ip'}[typ]
    if val == APPLE_DIRECT_FIRST:
        state['apple_direct'] = True
    if val == CN_FIRST:
        state['apple_direct'], state['cn'] = False, True
    if target == 'REJECT':
        state['reject_seen'] = True
    if target == '专线':
        name = 'lib-ai'
    elif target == 'REJECT':
        name = 'lib-ads'
    elif val in CUSTOM_DIRECT:
        name = 'lib-direct-custom'
    elif val in LAN:
        name = 'lib-lan'
    elif val == '17.0.0.0/8':
        name = 'lib-apple-direct'
    elif target == '小小' and kind == 'ip' and val.startswith(GOOGLE_CN_PREFIX):
        name = 'lib-google-cn'
    elif target == '小小' and (kind == 'ip' or val in TELEGRAM_DOMAINS):
        name = 'lib-telegram'
    elif target == '小小' and val in APPLE_PROXY:
        name = 'lib-apple-proxy'
    elif target == '小小' and not state['reject_seen']:
        # Clash matches these before the ad block: keep them in a set that is
        # ordered ahead of lib-ads
        name = 'lib-proxy-key'
    elif target == '小小':
        name = 'lib-proxy'
    elif target == 'DIRECT' and state['apple_direct']:
        name = 'lib-apple-direct'
    elif target == 'DIRECT' and state['cn']:
        name = 'lib-cn-direct'
    elif target == 'DIRECT' and val in ('cn', '-cn'):
        name = 'lib-cn-tld'
    else:
        raise SystemExit(f'unassigned: {l}')
    put(name, kind, val)
    if val == CN_LAST:
        state['cn'] = False


def covered(kind, v, items):
    """v is redundant inside its own set."""
    for k2, v2 in items:
        if (k2, v2) == (kind, v):
            continue
        if k2 == 'suffix' and kind in ('domain', 'suffix') and (v == v2 or v.endswith('.' + v2)):
            return True
        if k2 == 'keyword' and kind in ('domain', 'suffix') and v2 in v:
            return True
    return False


ORDER = [
    ('lib-lan', '局域网与保留地址', 'direct',
     '建议：直连，放在最前面。.local、内网 / 运营商级 NAT / 组播地址和 AdGuard 本地域名。'),
    ('lib-direct-custom', '指定直连（个人例外）', 'direct',
     '建议：直连，放在最前面。几个固定 IP、网站和安全浏览检查（safebrowsing）。'),
    ('lib-ai', 'AI 服务（专线）', 'proxy',
     '原「专线」分组。建议：走固定的美国专线节点。OpenAI、Claude、Poe、Bing、Stripe 支付、人机验证、微软登录、Datadog / Sentry 统计，以及 Anthropic 的 IP 段。'),
    ('lib-apple-proxy', 'Apple 开发者与证书（走代理）', 'proxy',
     '建议：走代理，必须放在「Apple 与 iCloud 直连」之前，否则会被 apple.com 直连先接走。'),
    ('lib-apple-direct', 'Apple 与 iCloud 直连', 'direct',
     '建议：直连。apple.com、iCloud、App Store 图片和 Apple / Akamai CDN，以及 Apple 的 17.0.0.0/8。'),
    ('lib-cn-direct', '国内常用网站直连', 'direct',
     '建议：直连。淘宝、京东、B 站、腾讯、网易、知乎、Office 等国内常用网站和 CDN。'),
    ('lib-proxy-key', '海外主要服务（走代理）', 'proxy',
     '原「小小」分组的前半部分。建议：走代理，放在「广告与跟踪拦截」之前。Google / YouTube / Gmail / Twitter / Facebook / Instagram / Amazon / Dropbox / WhatsApp 关键字，以及 Discord、npm、linux.do。'),
    ('lib-ads', '广告与跟踪拦截', 'block',
     '建议：拦截，放在「海外主要服务」之后。注意含关键字 usage、openx 等，会拦截所有带这些词的域名，误拦时去掉这一条。'),
    ('lib-proxy', '海外常用网站（走代理）', 'proxy',
     '原「小小」分组的后半部分。建议：走代理。GitHub、Cloudflare、Wikipedia、Spotify 等常见海外网站和 CDN。'),
    ('lib-telegram', 'Telegram', 'proxy',
     '建议：走代理。Telegram 的域名和服务器 IP 段。'),
    ('lib-google-cn', 'Google 国内 IP（走代理）', 'proxy',
     '建议：走代理。Google 在国内的服务 IP（services.googleapis.cn 等会解析到这些地址）。'),
    ('lib-cn-tld', '国内域名后缀 .cn', 'direct',
     '建议：直连，放在「海外常用网站」之后（google.cn 等应先被上面的规则接走）。所有 .cn 域名和带 -cn 的域名。'),
]


def golist(vals):
    return '[]string{' + ', '.join('"' + v + '"' for v in vals) + '}'


buf = []
total = 0
for order, (name, label, suggest, note) in enumerate(ORDER):
    items = sets.get(name, [])
    items = [(k, v) for (k, v) in items if not covered(k, v, items) or skipped.append(f'covered inside {name}: {k},{v}')]
    total += len(items)
    dom = [v for k, v in items if k == 'domain']
    suf = [v for k, v in items if k == 'suffix']
    kw = [v for k, v in items if k == 'keyword']
    ips = [v for k, v in items if k == 'ip']
    rules = []
    if dom or suf or kw:
        f = []
        if dom:
            f.append('Domain: ' + golist(dom))
        if suf:
            f.append('DomainSuffix: ' + golist(suf))
        if kw:
            f.append('DomainKeyword: ' + golist(kw))
        rules.append('{' + ', '.join(f) + '}')
    if ips:
        rules.append('{IPCIDR: ' + golist(ips) + '}')
    buf.append(f'''	{{Since: 1, Order: {order + 1}, Suggest: "{suggest}", UserRuleSet: UserRuleSet{{
		Name: "{name}", Label: "{label}", Kind: RuleSetInline,
		Note: "{note}",
		Rules: []RuleMatch{{
			{(','+chr(10)+chr(9)*3).join(rules)},
		}},
	}}}},''')

open(out, 'w', encoding='utf-8').write('''// Code generated from a curated Clash rule list; edit by hand only with care.

package model

// RuleLibrary (v0.11 规则库) is the built-in catalogue of inline rule sets.
// Sets are seeded once into Settings.RuleSets (the store remembers the
// highest Since it seeded, so a set the user deleted never comes back).
// They have no effect until a rule references them.
var RuleLibrary = []LibraryRuleSet{
''' + '\n'.join(buf) + '\n}\n')
print(f'{len(ORDER)} sets, {total} entries', file=sys.stderr)
for s in skipped:
    print('  ' + s, file=sys.stderr)
