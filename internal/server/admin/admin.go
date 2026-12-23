// Package admin 은 admin 포트의 운영 API 이다.
package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/server/httpx"
	"github.com/rcnd-labs/lipot/internal/service/auth"
	"github.com/rcnd-labs/lipot/internal/service/settings"
	"github.com/rcnd-labs/lipot/internal/service/status"
)

const maxBody = 4 << 10

// PurgeCounts 는 정리 한 번에 지운 수이다.
type PurgeCounts struct {
	Entries int `json:"entries_deleted"`
	Tokens  int `json:"tokens_deleted"`
}

// Purge 는 만료 정리를 지금 한 번 실행한다.
type Purge func(ctx context.Context, removedServices bool) (PurgeCounts, error)

// Deps 는 운영 API 가 쓰는 것들이다.
type Deps struct {
	Settings *settings.Manager
	Auth     *auth.Authenticator
	Purge    Purge
	Metrics  *status.Metrics
	Entries  status.EntryCounter
}

type handler struct{ Deps }

// Register 는 운영 API 를 mux 에 등록한다. guard 는 admin Token 을 확인한다.
func Register(mux *http.ServeMux, deps Deps, guard httpx.Guard) {
	h := handler{deps}
	const apps = "/v1/admin/services/{serviceId}/apps"
	mux.HandleFunc("GET "+apps, guard("ListServiceApps", h.listApps))
	mux.HandleFunc("DELETE "+apps+"/{appId}/token", guard("RevokeAppToken", h.revokeApp))
	mux.HandleFunc("POST /v1/admin/reload", guard("ReloadConfig", h.reload))
	mux.HandleFunc("POST /v1/admin/purge", guard("PurgeEntries", h.purge))
	// 지표는 인증 없이 읽는다. admin 포트를 로컬 주소에 두는 것에 의존한다.
	mux.HandleFunc("GET /metrics", httpx.Named("Metrics", h.metrics))
}

func (h handler) metrics(w http.ResponseWriter, r *http.Request) {
	var out bytes.Buffer
	if err := h.Metrics.Write(r.Context(), &out, h.Entries); err != nil {
		httpx.Error(r.Context(), w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write(out.Bytes())
}

// audit 은 누가 어떤 운영 작업을 했는지 남긴다.
func audit(ctx context.Context, action string, attrs ...any) {
	p := httpx.Principal(ctx)
	logs.InfoContext(ctx, "admin: "+action, append([]any{
		logs.Any("app_id", p.AppID), logs.Any("instance_id", p.InstanceID), logs.Any("key_id", p.KeyID),
	}, attrs...)...)
}

func flag(q url.Values, name string) (bool, error) {
	if !q.Has(name) {
		return false, nil
	}
	v, err := strconv.ParseBool(q.Get(name))
	if err != nil || len(q[name]) > 1 {
		return false, model.NewError(model.CodeBadRequest, "invalid "+name)
	}
	return v, nil
}

type appBody struct {
	AppID      string    `json:"app_id"`
	InstanceID string    `json:"instance_id"`
	Status     string    `json:"status"`
	KeyID      string    `json:"key_id"`
	IssuedAt   time.Time `json:"issued_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Token      string    `json:"token,omitempty"`
}

func (h handler) listApps(w http.ResponseWriter, r *http.Request) {
	ctx, serviceID := r.Context(), r.PathValue("serviceId")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		httpx.Error(ctx, w, model.NewError(model.CodeBadRequest, "invalid query"))
		return
	}
	includeToken, err := flag(q, "includeToken")
	if err != nil {
		httpx.Error(ctx, w, err)
		return
	}
	includeInactive, err := flag(q, "includeInactive")
	if err != nil {
		httpx.Error(ctx, w, err)
		return
	}
	apps, err := h.Auth.ListApps(ctx, serviceID, includeInactive, httpx.Now(ctx))
	if err != nil {
		httpx.Error(ctx, w, err)
		return
	}
	out := make([]appBody, len(apps))
	for i, a := range apps {
		rec := a.Record
		out[i] = appBody{AppID: rec.AppID, InstanceID: rec.InstanceID, Status: a.Status, KeyID: rec.KeyID,
			IssuedAt: rec.IssuedAt, ExpiresAt: rec.ExpiresAt}
		if includeToken {
			out[i].Token = rec.Token
		}
	}
	if includeToken {
		audit(ctx, "Token 원문 조회", logs.Any("service_id", serviceID), logs.Any("count", len(out)))
		w.Header().Set("Cache-Control", "no-store")
	}
	httpx.JSON(w, http.StatusOK, map[string][]appBody{"apps": out})
}

func (h handler) revokeApp(w http.ResponseWriter, r *http.Request) {
	ctx, serviceID, appID := r.Context(), r.PathValue("serviceId"), r.PathValue("appId")
	if err := h.Auth.RevokeApp(ctx, serviceID, appID, httpx.Now(ctx)); err != nil {
		httpx.Error(ctx, w, err)
		return
	}
	audit(ctx, "Token 강제 폐기", logs.Any("service_id", serviceID), logs.Any("target_app_id", appID))
	w.WriteHeader(http.StatusNoContent)
}

// keys 는 설정에서 켜져 있는 Key 의 ID 이다.
func keys(s *model.Snapshot) []string {
	out := []string{}
	for id, k := range s.KeyIndex {
		if k.Key.Enabled {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// diff 는 after 에 더해진 것과 빠진 것이다.
func diff(before, after []string) (added, removed []string) {
	for _, v := range after {
		if !slices.Contains(before, v) {
			added = append(added, v)
		}
	}
	for _, v := range before {
		if !slices.Contains(after, v) {
			removed = append(removed, v)
		}
	}
	return added, removed
}

func (h handler) reload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	before := h.Settings.Current()
	warnings, err := h.Settings.Reload()
	if err != nil {
		logs.ErrorContext(ctx, "설정 재로딩 실패, 기존 설정을 유지한다", logs.Any("error", err.Error()))
		audit(ctx, "설정 재로딩 실패")
		httpx.Error(ctx, w, err)
		return
	}
	after := h.Settings.Current()
	services := func(s *model.Snapshot) []string { return slices.Sorted(maps.Keys(s.Services)) }
	addedServices, removedServices := diff(services(before), services(after))
	addedKeys, removedKeys := diff(keys(before), keys(after))
	audit(ctx, "설정 재로딩",
		logs.Any("added_services", addedServices), logs.Any("removed_services", removedServices),
		logs.Any("added_keys", addedKeys), logs.Any("removed_keys", removedKeys), logs.Any("warnings", warnings))
	if warnings == nil {
		warnings = []string{}
	}
	httpx.JSON(w, http.StatusOK, map[string][]string{"warnings": warnings})
}

func (h handler) purge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		RemovedServices bool `json:"removed_services"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody || (len(body) > 0 && json.Unmarshal(body, &req) != nil) {
		httpx.Error(ctx, w, model.NewError(model.CodeBadRequest, "invalid body"))
		return
	}
	counts, err := h.Purge(ctx, req.RemovedServices)
	audit(ctx, "만료 정리", logs.Any("removed_services", req.RemovedServices),
		logs.Any("entries_deleted", counts.Entries), logs.Any("tokens_deleted", counts.Tokens))
	if err != nil {
		httpx.Error(ctx, w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, counts)
}
