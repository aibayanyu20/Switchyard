#!/bin/bash
# detect_legacy.sh：识别这台服务器上已有的 Trojan 安装（只读，不做任何改动）
#
# 用法（root）：
#   bash detect_legacy.sh
#   ssh root@host 'bash -s' < detect_legacy.sh
#   DETECT_LEGACY_LIB=1 . detect_legacy.sh   # 只加载函数，不执行
#
# 只输出 key=value 行（每个 key 恰好一行，顺序固定），不输出明文密码：
#   legacy=A1|A2|A3|A4|S|M|none|unknown
#     A1 trojan-gfw（/usr/src/trojan/server.conf），acme.sh standalone 证书
#     A2 同 A1，但 acme.sh 的域名记录里有 Le_Webroot（webroot 方式）
#     A3 trojan-quickstart（/usr/local/etc/trojan/config.json + /usr/local/bin/trojan）
#     A4 Xray 版（/usr/local/etc/xray/config.json，服务名 trojan）
#     S  新结构，/etc/switchyard-relay/owner 为 standalone（独立脚本安装）
#     M  新结构，owner 为 <实例ID>:<服务器ID>（由 Switchyard 管理）
#        旁边还有运行中的旧 trojan 服务时按旧服务输出 A1-A4，owner 照常输出
#     none 没有发现任何 Trojan 安装；unknown 发现了一部分，但无法识别
#   domain= port= passwords_b64=（换行分隔的密码整体 base64，单行）
#   cert_path= key_path= cert_not_after=（unix 秒，未知为空）
#   service= webroot= download_dir=（伪装站目录下随机目录名，没有为空）
#   owner= details=（单行中文说明）
#
# 只依赖 bash、coreutils、sed、grep、awk；有 openssl 时才读取证书信息。

# JSON 词法：每个 token 一行。s:<字符串内容> / p:<标点> / v:<数字、true、false、null>
# 字符串里只还原 \" \\ \/，其它转义保持原样（不会产生换行）。
dl_json_tokens() {
  awk '
  BEGIN { RS = "\001" }
  {
    n = length($0); i = 1
    while (i <= n) {
      c = substr($0, i, 1)
      if (c == "\"") {
        s = ""; i++
        while (i <= n) {
          c = substr($0, i, 1)
          if (c == "\\") {
            d = substr($0, i + 1, 1)
            if (d == "\"" || d == "\\" || d == "/") s = s d; else s = s c d
            i += 2; continue
          }
          if (c == "\"") break
          s = s c; i++
        }
        print "s:" s; i++; continue
      }
      if (index("{}[]:,", c)) { print "p:" c; i++; continue }
      if (c ~ /[ \t\r\n]/) { i++; continue }
      v = ""
      while (i <= n) {
        c = substr($0, i, 1)
        if (index("{}[]:,\" \t\r\n", c)) break
        v = v c; i++
      }
      if (v != "") print "v:" v
    }
  }' "$1" 2>/dev/null
}

# 取第一个 "key": <标量> 的值
dl_json_first() {
  dl_json_tokens "$1" | awk -v k="$2" '
    st == 0 && $0 == "s:" k { st = 1; next }
    st == 1 { if ($0 == "p::") { st = 2; next } st = 0 }
    st == 2 { if ($0 ~ /^[sv]:/) { print substr($0, 3); exit } st = 0 }'
}

# "key": [ "a", "b" ] 里的全部字符串（trojan-gfw 的 password 数组）
dl_json_str_array() {
  dl_json_tokens "$1" | awk -v k="$2" '
    st == 0 && $0 == "s:" k { st = 1; next }
    st == 1 { if ($0 == "p::") { st = 2; next } st = 0; next }
    st == 2 { if ($0 == "p:[") { st = 3; next } st = 0; next }
    st == 3 { if ($0 == "p:]") { st = 0; next } if ($0 ~ /^s:/ && substr($0, 3) != "") print substr($0, 3) }'
}

# 出现在 after 键之后的全部 "key": "字符串"（Xray 的 clients[].password、sing-box 的 users[].password）
dl_json_str_after() {
  dl_json_tokens "$1" | awk -v k="$2" -v a="$3" '
    $0 == "s:" a { seen = 1 }
    st == 0 && $0 == "s:" k { st = 1; next }
    st == 1 { if ($0 == "p::") { st = 2; next } st = 0; next }
    st == 2 { if (seen && $0 ~ /^s:/ && substr($0, 3) != "") print substr($0, 3); st = 0 }'
}

dl_clean() { printf '%s' "$1" | tr -d '\000-\037'; }
dl_kv() { printf '%s=%s\n' "$1" "$(dl_clean "$2")"; }

# 证书：域名（SAN 第一个 DNS，退回 CN）和到期时间
dl_cert_domain() {
  command -v openssl >/dev/null 2>&1 || return 0
  [ -s "$1" ] || return 0
  local d
  d=$(openssl x509 -in "$1" -noout -ext subjectAltName 2>/dev/null | tr ',' '\n' | sed -n 's/^[[:space:]]*DNS:\([^[:space:]]*\).*/\1/p' | head -1)
  [ -n "$d" ] || d=$(openssl x509 -in "$1" -noout -subject 2>/dev/null | sed -n 's/.*CN *= *\([^,/]*\).*/\1/p' | tr -d ' ')
  printf '%s' "$d"
}
dl_cert_end() {
  command -v openssl >/dev/null 2>&1 || return 0
  [ -s "$1" ] || return 0
  local e
  e=$(openssl x509 -in "$1" -noout -enddate 2>/dev/null | cut -d= -f2)
  [ -n "$e" ] && date -d "$e" +%s 2>/dev/null
}

# 找 acme.sh 的域名记录：优先匹配证书路径，其次匹配域名
dl_acme_conf() {
  local cert="$1" dom="$2" home f
  for home in /root/.acme.sh "${HOME:-/root}/.acme.sh"; do
    [ -d "$home" ] || continue
    for f in "$home"/*/*.conf; do
      [ -f "$f" ] || continue
      case "$f" in */account.conf | */ca/*) continue ;; esac
      grep -q '^Le_Domain=' "$f" 2>/dev/null || continue
      if [ -n "$cert" ] && grep -Eq "^Le_Real(FullChain|Cert)Path='?$cert'?$" "$f" 2>/dev/null; then
        printf '%s' "$f"
        return 0
      fi
    done
    if [ -n "$dom" ]; then
      for f in "$home/${dom}_ecc/${dom}.conf" "$home/${dom}/${dom}.conf"; do
        [ -f "$f" ] && { printf '%s' "$f"; return 0; }
      done
    fi
  done
  return 0
}
dl_acme_val() { sed -n "s/^$2='\{0,1\}\([^']*\)'\{0,1\}$/\1/p" "$1" 2>/dev/null | head -1; }

# 服务名：ExecStart 里包含给定路径的 systemd 服务
dl_find_service() {
  local f
  for f in /etc/systemd/system/*.service /lib/systemd/system/*.service /usr/lib/systemd/system/*.service; do
    [ -f "$f" ] || continue
    if grep -E '^[[:space:]]*ExecStart=' "$f" 2>/dev/null | grep -qF "$1"; then
      basename "$f" .service
      return 0
    fi
  done
  return 0
}

# nginx 网站根目录和 server_name
dl_nginx_root() {
  local f r
  for f in /etc/nginx/nginx.conf /etc/nginx/conf.d/*.conf /etc/nginx/sites-enabled/*; do
    [ -f "$f" ] || continue
    r=$(awk '$1=="root"{gsub(";","",$2); print $2; exit}' "$f" 2>/dev/null)
    [ -n "$r" ] && { printf '%s' "${r%/}"; return 0; }
  done
  [ -d /usr/share/nginx/html ] && printf '%s' /usr/share/nginx/html
  return 0
}
dl_nginx_name() {
  local f
  for f in /etc/nginx/nginx.conf /etc/nginx/conf.d/*.conf /etc/nginx/sites-enabled/*; do
    [ -f "$f" ] || continue
    awk '$1=="server_name"{gsub(";","",$2); if ($2!="_" && $2!="localhost" && $2 ~ /\./) {print $2; exit}}' "$f" 2>/dev/null
  done | head -1
}

# 客户端下载用的随机目录（16 位十六进制，里面有客户端包或 clash.yaml）
dl_download_dir() {
  local root="$1" x n
  [ -n "$root" ] && [ -d "$root" ] || return 0
  for x in "$root"/*; do
    [ -d "$x" ] || continue
    n=$(basename "$x")
    printf '%s' "$n" | grep -Eq '^[0-9a-f]{16}$' || continue
    if [ -f "$x/clash.yaml" ] || [ -f "$x/trojan-cli.zip" ] || [ -f "$x/trojan-mac.zip" ]; then
      printf '%s' "$n"
      return 0
    fi
  done
  return 0
}

# 由 Switchyard 管理的服务器上是否还有运行中的旧服务（判断顺序和下面的识别一致）
dl_old_active() {
  local svc=""
  if [ -f /usr/local/etc/xray/config.json ]; then
    svc=$(dl_find_service /usr/local/bin/xray)
    [ "$svc" = trojan ] || return 1
  elif [ -f /usr/local/etc/trojan/config.json ] && [ -x /usr/local/bin/trojan ]; then
    svc=$(dl_find_service /usr/local/bin/trojan)
  elif [ -f /usr/src/trojan/server.conf ]; then
    svc=$(dl_find_service /usr/src/trojan/trojan)
  fi
  [ -n "$svc" ] && systemctl is-active --quiet "$svc" 2>/dev/null
}

dl_b64() { [ -n "$1" ] && printf '%s' "$1" | base64 | tr -d '\n'; }

detect_legacy_main() {
  local legacy="none" domain="" port="" pw="" cert="" key="" end="" service="" webroot="" ddir="" owner="" details=""
  local conf acmef wr found="" n days lt x
  local own=/etc/switchyard-relay/owner

  [ -f "$own" ] && owner=$(head -c 128 "$own" | head -1 | tr -d '\r\n')
  if [ -f "$own" ] && ! { printf '%s' "$owner" | grep -Eq '^[0-9a-f]+:[0-9]+$' && dl_old_active; }; then
    if [ "$owner" = "standalone" ]; then
      legacy=S
    elif printf '%s' "$owner" | grep -Eq '^[0-9a-f]+:[0-9]+$'; then
      legacy=M
    else
      legacy=unknown
      details="发现 $own，但内容无法识别"
    fi
    service=switchyard-relay
    if [ -f /etc/switchyard-relay/state.env ]; then
      domain=$(sed -n 's/^DOMAIN=//p' /etc/switchyard-relay/state.env | head -1 | tr -d "\"'")
    fi
    conf=/etc/switchyard-relay/config.json
    if [ -f "$conf" ]; then
      port=$(dl_json_first "$conf" listen_port)
      cert=$(dl_json_first "$conf" certificate_path)
      key=$(dl_json_first "$conf" key_path)
      [ "$legacy" = S ] && pw=$(dl_json_str_after "$conf" password users)
    fi
    if [ -z "$cert" ] && [ -n "$domain" ]; then
      for x in /var/lib/switchyard-relay/acme/certificates/*/"$domain"/"$domain".crt; do
        [ -f "$x" ] && cert=$x && key=${x%.crt}.key && break
      done
    fi
    [ -n "$cert" ] && end=$(dl_cert_end "$cert")
    [ -n "$domain" ] || domain=$(dl_cert_domain "$cert")
    webroot=$(dl_nginx_root)
    if [ -f /etc/switchyard-relay/standalone.env ]; then
      ddir=$(sed -n 's/^DOWNLOAD_DIR=//p' /etc/switchyard-relay/standalone.env | head -1)
    fi
    [ -n "$ddir" ] || ddir=$(dl_download_dir "$webroot")
    case "$legacy" in
      S) details="新结构（独立脚本安装），域名 ${domain:-未知}" ;;
      M) details="新结构，由 Switchyard 管理（$owner），独立脚本不会改动" ;;
    esac
  elif [ -f /usr/local/etc/xray/config.json ]; then
    conf=/usr/local/etc/xray/config.json
    service=$(dl_find_service /usr/local/bin/xray)
    port=$(dl_json_first "$conf" port)
    pw=$(dl_json_str_after "$conf" password clients)
    cert=$(dl_json_first "$conf" certificateFile)
    key=$(dl_json_first "$conf" keyFile)
    if [ "$service" = trojan ] && grep -q '"trojan"' "$conf" 2>/dev/null; then
      legacy=A4
    else
      legacy=unknown
      details="发现 Xray 配置 $conf，但不是本脚本安装的 trojan 服务（服务名 ${service:-无}）"
    fi
  elif [ -f /usr/local/etc/trojan/config.json ] && [ -x /usr/local/bin/trojan ]; then
    conf=/usr/local/etc/trojan/config.json
    legacy=A3
    service=$(dl_find_service /usr/local/bin/trojan)
    port=$(dl_json_first "$conf" local_port)
    pw=$(dl_json_str_array "$conf" password)
    cert=$(dl_json_first "$conf" cert)
    key=$(dl_json_first "$conf" key)
  elif [ -f /usr/src/trojan/server.conf ]; then
    conf=/usr/src/trojan/server.conf
    legacy=A1
    service=$(dl_find_service /usr/src/trojan/trojan)
    port=$(dl_json_first "$conf" local_port)
    pw=$(dl_json_str_array "$conf" password)
    cert=$(dl_json_first "$conf" cert)
    key=$(dl_json_first "$conf" key)
    [ -x /usr/src/trojan/trojan ] || found="（程序 /usr/src/trojan/trojan 不存在）"
  else
    for x in /usr/src/trojan /usr/src/trojan-cert /usr/local/bin/trojan /usr/local/etc/trojan \
      /etc/systemd/system/trojan.service /lib/systemd/system/trojan.service /usr/lib/systemd/system/trojan.service /etc/switchyard-relay; do
      [ -e "$x" ] && found="$found $x"
    done
    if [ -n "$found" ]; then
      legacy=unknown
      details="发现：${found# }，但无法识别安装类型"
    else
      details="没有发现 Trojan 安装"
    fi
  fi

  case "$legacy" in
    A1 | A3 | A4)
      [ -n "$cert" ] && end=$(dl_cert_end "$cert")
      domain=$(dl_cert_domain "$cert")
      acmef=$(dl_acme_conf "$cert" "$domain")
      if [ -z "$domain" ] && [ -n "$acmef" ]; then domain=$(dl_acme_val "$acmef" Le_Domain); fi
      [ -n "$domain" ] || domain=$(dl_nginx_name)
      [ -n "$acmef" ] || acmef=$(dl_acme_conf "" "$domain")
      webroot=$(dl_nginx_root)
      if [ "$legacy" = A1 ] && [ -n "$acmef" ]; then
        wr=$(dl_acme_val "$acmef" Le_Webroot)
        case "$wr" in '' | no) ;; *) legacy=A2 ;; esac
      fi
      ddir=$(dl_download_dir "$webroot")
      n=0
      [ -n "$pw" ] && n=$(printf '%s\n' "$pw" | grep -c .)
      lt=""
      if [ -n "$end" ]; then
        days=$(((end - $(date +%s)) / 86400))
        lt="，证书剩余 ${days} 天"
      fi
      case "$legacy" in
        A1) details="trojan-gfw（acme.sh standalone 证书）" ;;
        A2) details="trojan-gfw（acme.sh webroot 证书）" ;;
        A3) details="trojan-quickstart" ;;
        A4) details="Xray（trojan 协议，服务名 trojan）" ;;
      esac
      [ -n "$owner" ] && found="$found，旁边还有 Switchyard 部署的服务"
      details="$details$found，域名 ${domain:-未知}，端口 ${port:-未知}，${n} 个密码$lt"
      ;;
  esac

  dl_kv legacy "$legacy"
  dl_kv domain "$domain"
  dl_kv port "$port"
  dl_kv passwords_b64 "$(dl_b64 "$pw")"
  dl_kv cert_path "$cert"
  dl_kv key_path "$key"
  dl_kv cert_not_after "$end"
  dl_kv service "$service"
  dl_kv webroot "$webroot"
  dl_kv download_dir "$ddir"
  dl_kv owner "$owner"
  dl_kv details "$details"
}

if [ "${DETECT_LEGACY_LIB:-0}" != 1 ]; then
  detect_legacy_main
fi
