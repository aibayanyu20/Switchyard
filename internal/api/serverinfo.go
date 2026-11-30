package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"switchyard/internal/model"
)

// 我的服务器 bookkeeping (v0.11): note, provider, price, purchase / expiry
// dates, renewal site and auto-renew. Saved apart from the deploy spec, so
// editing it never marks a server as having undeployed changes.

const (
	maxServerNote   = 2000
	maxServerField  = 64
	serverWarnDays  = 7 // remind this many days before expiry
	serverInfoAlert = "server_expiring"
)

// normServerInfo trims and validates i in place.
func normServerInfo(i *model.ServerInfo) []string {
	var p []string
	i.Note = strings.TrimSpace(strings.ReplaceAll(i.Note, "\r\n", "\n"))
	i.Provider = strings.TrimSpace(i.Provider)
	i.Price = strings.TrimSpace(i.Price)
	i.PurchasedAt = strings.TrimSpace(i.PurchasedAt)
	i.ExpiresAt = strings.TrimSpace(i.ExpiresAt)
	i.RenewURL = strings.TrimSpace(i.RenewURL)
	if utf8.RuneCountInString(i.Note) > maxServerNote || strings.ContainsRune(i.Note, 0) {
		p = append(p, fmt.Sprintf("备注最多 %d 个字", maxServerNote))
	}
	for label, v := range map[string]string{"服务商": i.Provider, "费用": i.Price} {
		if utf8.RuneCountInString(v) > maxServerField || strings.ContainsAny(v, "\r\n\x00") {
			p = append(p, fmt.Sprintf("%s最多 %d 个字，不能换行", label, maxServerField))
		}
	}
	for label, v := range map[string]string{"购买日期": i.PurchasedAt, "到期日期": i.ExpiresAt} {
		if v == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			p = append(p, label+"格式不对（例如 2026-12-31）")
		}
	}
	if i.PurchasedAt != "" && i.ExpiresAt != "" && i.ExpiresAt < i.PurchasedAt {
		p = append(p, "到期日期不能早于购买日期")
	}
	if i.RenewURL != "" {
		u, err := url.Parse(i.RenewURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(i.RenewURL) > 2048 || strings.ContainsAny(i.RenewURL, " \r\n") {
			p = append(p, "续费网址必须是 http(s):// 开头的网址")
		}
	}
	return p
}

// handleServerInfo: PUT /api/servers/{id}/info body ServerInfo → {server}.
func (s *Server) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var info model.ServerInfo
	if !decodeJSON(w, r, maxBodyBytes, &info) {
		return
	}
	if p := normServerInfo(&info); len(p) > 0 {
		writeProblems(w, "服务器信息填写不对", p)
		return
	}
	if _, err := s.st.SetServerInfo(r.Context(), id, info); err != nil {
		s.writeStoreErr(w, err)
		return
	}
	s.evaluateServerExpiry(r.Context(), s.now())
	v, err := s.relayViewByID(r.Context(), id)
	if err != nil {
		s.writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": v, "relay": v})
}

// daysLeft is the number of whole days from now (local date) to the expiry
// date ("" / invalid → ok=false). 0 = expires today, < 0 = expired.
func daysLeft(expires string, now time.Time) (int, bool) {
	if expires == "" {
		return 0, false
	}
	// calendar days: both dates at UTC midnight, so a DST change in the
	// local zone cannot shorten a day to 23 hours
	d, err := time.Parse(time.DateOnly, expires)
	if err != nil {
		return 0, false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return int(d.Sub(today).Hours() / 24), true
}

// evaluateServerExpiry raises / clears the 快到期 alert of every server.
// Auto-renewing servers are only flagged once expired (renewal failed?).
func (s *Server) evaluateServerExpiry(ctx context.Context, now time.Time) {
	rls, err := s.st.ListRelays(ctx)
	if err != nil {
		return
	}
	for _, r := range rls {
		ref := "server:" + strconv.FormatInt(r.ID, 10)
		left, ok := daysLeft(r.Info.ExpiresAt, now.Local())
		switch {
		case !ok:
			_ = s.st.ClearAlert(ctx, serverInfoAlert, ref)
		case left < 0:
			msg := fmt.Sprintf("服务器「%s」已于 %s 到期", r.Name, r.Info.ExpiresAt)
			if r.Info.AutoRenew {
				msg += "（设置了自动续费，请确认是否续费成功）"
			}
			_ = s.st.RaiseAlert(ctx, serverInfoAlert, ref, model.AlertCrit, msg)
		case left <= serverWarnDays && !r.Info.AutoRenew:
			when := fmt.Sprintf("%d 天后", left)
			if left == 0 {
				when = "今天"
			}
			_ = s.st.RaiseAlert(ctx, serverInfoAlert, ref, model.AlertWarn, fmt.Sprintf("服务器「%s」%s到期（%s），记得续费", r.Name, when, r.Info.ExpiresAt))
		default:
			_ = s.st.ClearAlert(ctx, serverInfoAlert, ref)
		}
	}
}
