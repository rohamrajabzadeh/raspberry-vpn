package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/core"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/store"
	"github.com/rohamrajabzadeh/raspberry-vpn/internal/subs"
)

// subView is a subscription as the panel sees it. The URL itself is not
// returned: it carries the account token, and the panel only needs to show
// which provider it points at.
type subView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Host           string `json:"host"`
	ServerCount    int    `json:"server_count"`
	FetchViaTunnel bool   `json:"fetch_via_tunnel"`
	LastFetchAt    *int64 `json:"last_fetch_at"`
	LastStatus     string `json:"last_status"`
	Upload         int64  `json:"userinfo_upload"`
	Download       int64  `json:"userinfo_download"`
	Total          int64  `json:"userinfo_total"`
	Expire         int64  `json:"userinfo_expire"`
	CreatedAt      int64  `json:"created_at"`
}

func viewOfSub(sub *store.Subscription, count int) subView {
	host := ""
	if u, err := url.Parse(sub.URL); err == nil {
		host = u.Hostname()
	}
	return subView{
		ID: sub.ID, Name: sub.Name, Host: host, ServerCount: count,
		FetchViaTunnel: sub.FetchViaTunnel, LastFetchAt: sub.LastFetchAt, LastStatus: sub.LastStatus,
		Upload: sub.Upload, Download: sub.Download, Total: sub.Total, Expire: sub.Expire,
		CreatedAt: sub.CreatedAt,
	}
}

func (s *Server) handleListSubs(w http.ResponseWriter, _ *http.Request) {
	list, err := s.store.ListSubscriptions()
	if err != nil {
		internalErr(w, "list subscriptions", err)
		return
	}
	counts, _ := s.store.SubscriptionServerCounts()
	out := make([]subView, 0, len(list))
	for _, sub := range list {
		out = append(out, viewOfSub(sub, counts[sub.ID]))
	}
	writeJSON(w, http.StatusOK, out)
}

const maxSubURLLen = 2048

// checkSubURL accepts only http(s) URLs with a host.
func checkSubURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxSubURLLen {
		return nil, errors.New("subscription URL is missing or too long")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("subscription URL must start with http:// or https://")
	}
	return u, nil
}

func (s *Server) handleCreateSub(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"name"`
		URL            string `json:"url"`
		FetchViaTunnel bool   `json:"fetch_via_tunnel"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	u, err := checkSubURL(req.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_url", err.Error())
		return
	}
	name := u.Hostname()
	if req.Name != "" {
		var ok bool
		if name, ok = cleanName(req.Name); !ok {
			writeErr(w, http.StatusBadRequest, "bad_name", "name must be 1 to 80 characters")
			return
		}
	}
	sub := &store.Subscription{
		ID:             shortHash(u.String()),
		Name:           name,
		URL:            u.String(),
		FetchViaTunnel: req.FetchViaTunnel,
	}
	if existing, _ := s.store.GetSubscription(sub.ID); existing != nil {
		writeErr(w, http.StatusConflict, "exists", "this subscription was already added")
		return
	}
	if err := s.store.CreateSubscription(sub); err != nil {
		internalErr(w, "save subscription", err)
		return
	}

	// A subscription that cannot be fetched is not kept: an entry with no
	// servers and an error is just something to clean up.
	report, err := s.refreshSubscription(r.Context(), sub)
	if err != nil {
		_ = s.store.DeleteSubscription(sub.ID)
		s.logEvent(s.actor(r), "sub.create", false, map[string]any{"host": u.Hostname()})
		writeErrDetail(w, http.StatusBadGateway, "fetch_failed", "could not import this subscription", err.Error())
		return
	}
	s.logEvent(s.actor(r), "sub.create", true, map[string]any{"id": sub.ID, "imported": report.Imported})
	fresh, _ := s.store.GetSubscription(sub.ID)
	if fresh == nil {
		fresh = sub
	}
	writeJSON(w, http.StatusCreated, map[string]any{"subscription": viewOfSub(fresh, report.Imported), "import": report})
}

func (s *Server) handleUpdateSub(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req struct {
		Name           *string `json:"name"`
		FetchViaTunnel *bool   `json:"fetch_via_tunnel"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if sub, err := s.store.GetSubscription(id); err != nil || sub == nil {
		writeErr(w, http.StatusNotFound, "not_found", "subscription not found")
		return
	}
	if req.Name != nil {
		name, ok := cleanName(*req.Name)
		if !ok {
			writeErr(w, http.StatusBadRequest, "bad_name", "name must be 1 to 80 characters")
			return
		}
		if err := s.store.SetSubscriptionName(id, name); err != nil {
			internalErr(w, "rename subscription", err)
			return
		}
	}
	if req.FetchViaTunnel != nil {
		if err := s.store.SetSubscriptionTunnelFetch(id, *req.FetchViaTunnel); err != nil {
			internalErr(w, "update subscription", err)
			return
		}
	}
	s.logEvent(s.actor(r), "sub.update", true, map[string]any{"id": id})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleDeleteSub(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ids, err := s.store.SubscriptionServerIDs(id)
	if err != nil {
		internalErr(w, "read subscription", err)
		return
	}
	for _, sid := range ids {
		if why := s.routeInUse(sid); why != "" {
			writeErr(w, http.StatusConflict, "in_use",
				"One of this subscription's servers is in use. "+why)
			return
		}
	}
	if err := s.store.DeleteSubscription(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "subscription not found")
			return
		}
		internalErr(w, "delete subscription", err)
		return
	}
	s.logEvent(s.actor(r), "sub.delete", true, map[string]any{"id": id})
	// Re-apply so the removed servers leave the running config.
	if err := s.applyFromStore(s.base); err != nil {
		writeErrDetail(w, http.StatusBadGateway, "apply_failed",
			"the subscription was deleted, but the engine did not reload", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleRefreshSub(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sub, err := s.store.GetSubscription(id)
	if err != nil || sub == nil {
		writeErr(w, http.StatusNotFound, "not_found", "subscription not found")
		return
	}
	report, err := s.refreshSubscription(r.Context(), sub)
	if err != nil {
		s.logEvent(s.actor(r), "sub.refresh", false, map[string]any{"id": id})
		writeErrDetail(w, http.StatusBadGateway, "fetch_failed", "could not refresh this subscription", err.Error())
		return
	}
	s.logEvent(s.actor(r), "sub.refresh", true, map[string]any{"id": id, "imported": report.Imported})
	writeJSON(w, http.StatusOK, report)
}

// importReport summarizes a refresh for the UI.
type importReport struct {
	Total    int      `json:"total"`
	Imported int      `json:"imported"`
	Removed  int      `json:"removed"`
	Errors   []string `json:"errors"`
	Status   string   `json:"status"`
}

// refreshSubscription fetches a subscription and makes its server set match.
//
// It only touches the stored servers after a fetch that produced at least
// one server. Providers, captive portals and CDNs all answer "200 OK" with a
// web page when something is wrong; treating that as "the subscription is now
// empty" would silently delete every server the user has.
func (s *Server) refreshSubscription(ctx context.Context, sub *store.Subscription) (importReport, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	fail := func(err error) (importReport, error) {
		msg := safeFetchError(err)
		_ = s.store.SetSubscriptionError(sub.ID, "error: "+msg)
		return importReport{Status: "error: " + msg}, errors.New(msg)
	}

	client, err := s.httpClientForSub(sub)
	if err != nil {
		return fail(err)
	}
	fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := subs.Fetch(fctx, client, sub.URL)
	if err != nil {
		return fail(err)
	}
	if len(res.Servers) == 0 {
		return fail(fmt.Errorf("the response contained no usable servers (%d lines read)", res.Total))
	}

	removed, err := s.store.ReplaceSubscriptionServers(sub.ID, res.Servers, s.protectedServerIDs())
	if err != nil {
		return fail(fmt.Errorf("could not store the servers: %w", err))
	}

	var ui *store.SubUserInfo
	if res.UserInfo != nil {
		ui = &store.SubUserInfo{
			Upload: res.UserInfo.Upload, Download: res.UserInfo.Download,
			Total: res.UserInfo.Total, Expire: res.UserInfo.Expire,
		}
	}
	_ = s.store.UpdateSubscriptionMeta(sub.ID, "ok", ui)

	report := importReport{
		Total: res.Total, Imported: len(res.Servers), Removed: removed,
		Errors: orEmpty(res.Errors), Status: "ok",
	}
	if err := s.applyFromStore(s.base); err != nil {
		// The servers are stored; the engines kept their previous config.
		return report, fmt.Errorf("servers were imported, but the engine did not reload: %w", err)
	}
	// Fill in delays for the new servers in the background.
	s.autoTestAll()
	return report, nil
}

// safeFetchError turns a fetch error into text that is safe to store and
// show. Go's *url.Error embeds the full request URL, which for a subscription
// contains the account token.
func safeFetchError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	msg := err.Error()
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// httpClientForSub returns the HTTP client for fetching a subscription:
// direct, or through the tunnel when the subscription asks for it (so the
// ISP does not see the subscription host). The tunnel path uses sing-box's
// local mixed inbound as an HTTP proxy and requires an active VPN route —
// it fails rather than quietly fetching direct.
func (s *Server) httpClientForSub(sub *store.Subscription) (*http.Client, error) {
	if s.subClient != nil {
		return s.subClient(sub)
	}
	if !sub.FetchViaTunnel {
		return subs.NewHTTPClient(nil), nil
	}
	if st := s.core.Status(); st.State != core.ConnConnected {
		return nil, errors.New(`"Fetch through VPN" is on, but no VPN route is active`)
	}
	proxy := &url.URL{Scheme: "http", Host: fmt.Sprintf("%s:%d", core.TestInAddress, core.TestInPort)}
	return subs.NewHTTPClient(proxy), nil
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

func keepIDFromTag(tag string) string {
	const p = "srv-"
	if len(tag) > len(p) && tag[:len(p)] == p {
		return tag[len(p):]
	}
	return ""
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
