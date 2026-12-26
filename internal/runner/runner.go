// Package runner 는 서버의 생명주기와 의존성 조립을 맡는다.
package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/clocks"
	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/config"
	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
	"github.com/rcnd-labs/lipot/internal/repository/store/cached"
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
	"github.com/rcnd-labs/lipot/internal/server/admin"
	"github.com/rcnd-labs/lipot/internal/server/api"
	"github.com/rcnd-labs/lipot/internal/server/httpx"
	"github.com/rcnd-labs/lipot/internal/service/auth"
	"github.com/rcnd-labs/lipot/internal/service/entries"
	"github.com/rcnd-labs/lipot/internal/service/settings"
	"github.com/rcnd-labs/lipot/internal/service/status"
)

// Runner 는 lipot 서버이다.
type Runner struct {
	Settings *settings.Manager
	Version  string // /healthz 에 싣는 실행 파일의 버전

	entries        store.EntryStore
	tokens         store.TokenStore
	auth           *auth.Authenticator
	service, admin *httpx.Server
	purging        sync.Mutex // 정리는 하나씩 실행한다
	stopPurge      func()
	metrics        *status.Metrics
	shuttingDown   atomic.Bool
}

func New() *Runner { return &Runner{} }

// Options 는 서버에 필요한 apps 옵션이다.
func Options() []apps.AppOption {
	return []apps.AppOption{
		apps.WithRunAs(apps.RunAsServer),
		// 설정(console_log, log_base_path 등)대로 로거를 만든다.
		apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()),
	}
}

// Prepare 는 설정을 읽고 검증한다. 실패하면 기동을 중단한다.
func (r *Runner) Prepare(ctx context.Context, _ *apps.BaseAppConf) error {
	first, err := config.Load(config.Apps())
	if err != nil {
		return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("설정: %w", err))
	}
	r.Settings = settings.New(first, reload)
	report(ctx, "설정을 읽었다", first)

	r.metrics = status.New()
	entryDB, err := sqlite.OpenEntry(ctx, first.Store.Entry.Path, sqlite.Tuning{ReadConns: first.Store.Entry.ReadConns,
		CacheBytes: first.Store.Entry.CacheBytes})
	if err != nil {
		return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("항목 저장소: %w", err))
	}
	var entryStore store.EntryStore = entryDB
	if c := first.ReadCache; c.Enabled {
		withCache, err := cached.New(entryDB, c.TTL, int64(c.MaxBytes))
		if err != nil {
			return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("조회 캐시: %w", err))
		}
		r.metrics.SetCache(withCache.CacheStats)
		entryStore = withCache
		logs.InfoContext(ctx, "조회 캐시를 쓴다", logs.Any("ttl", c.TTL.String()), logs.Any("max_bytes", c.MaxBytes))
	}
	r.entries = r.metrics.Entries(entryStore)
	tokenDB, err := sqlite.OpenToken(ctx, first.Store.Token.Path)
	if err != nil {
		return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("Token 저장소: %w", err))
	}
	r.tokens = r.metrics.Tokens(tokenDB)
	if r.auth, err = auth.New(ctx, r.tokens, r.Settings, clocks.SystemClock().Now()); err != nil {
		return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("Token 적재: %w", err))
	}
	return nil
}

// reload 는 설정 파일을 다시 읽어 검증한다.
func reload() (*model.Snapshot, error) {
	if err := apps.ReloadConf(); err != nil {
		return nil, err
	}
	return config.Load(config.Apps())
}

func report(ctx context.Context, message string, s *model.Snapshot) {
	logs.InfoContext(ctx, message, logs.Any("services", len(s.Services)), logs.Any("listen", s.Server.Listen), logs.Any("admin_listen", s.Server.AdminListen))
	for _, w := range s.Warnings {
		logs.WarnContext(ctx, w)
	}
}

// check 는 요청을 처리할 수 있는 상태인지 확인한다.
func (r *Runner) check(ctx context.Context) error {
	if r.shuttingDown.Load() {
		return errors.New("shutting down")
	}
	return errors.Join(r.entries.Ping(ctx), r.tokens.Ping(ctx))
}

// handlers 는 서비스 포트와 admin 포트의 핸들러를 조립한다.
func (r *Runner) handlers(clk clocks.Clock) (service, adminHandler http.Handler) {
	health := httpx.HealthHandler(httpx.Health{
		AppID: r.appID(), InstanceID: apps.InstanceID(), Version: r.Version,
	}, r.check)

	if r.metrics == nil {
		r.metrics = status.New()
	}
	serviceMux, adminMux := http.NewServeMux(), http.NewServeMux()
	observe := func(o httpx.Outcome) {
		r.metrics.Observe(status.Request{API: o.API, Status: o.Status, Code: o.Code, Kind: o.Kind, Latency: o.Latency})
	}
	serviceMux.HandleFunc("GET /healthz", httpx.Named("CheckHealth", health))
	adminMux.HandleFunc("GET /healthz", httpx.Named("CheckHealth", health))
	httpx.RegisterAuth(serviceMux, r.auth, model.TokenService)
	httpx.RegisterAuth(adminMux, r.auth, model.TokenAdmin)
	admin.Register(adminMux, admin.Deps{
		Settings: r.Settings, Auth: r.auth, Metrics: r.metrics, Entries: r.entries,
		Purge: func(ctx context.Context, removedServices bool) (admin.PurgeCounts, error) {
			return r.purge(ctx, clk, removedServices)
		},
	}, httpx.Require(r.auth, auth.GroupAdmin))
	api.Register(serviceMux, entries.New(r.entries, r.Settings), httpx.Require(r.auth, auth.GroupService))
	return httpx.Wrap(clk, serviceMux, observe), httpx.Wrap(clk, adminMux, observe)
}

func (r *Runner) appID() string { return apps.GetConfStr("app_id", "") }

// Run 은 두 HTTP 서버를 시작한다.
func (r *Runner) Run(ctx context.Context) error {
	serviceHandler, adminHandler := r.handlers(clocks.SystemClock())
	listen := r.Settings.Current().Server
	onFail := func() { apps.Stop(apps.ExitCodeFail) }
	var err error
	if r.service, err = httpx.Start(ctx, listen.Listen, serviceHandler, onFail); err != nil {
		return apps.NewExitError(apps.ExitCodeFail, err)
	}
	if r.admin, err = httpx.Start(ctx, listen.AdminListen, adminHandler, onFail); err != nil {
		return apps.NewExitError(apps.ExitCodeFail, err)
	}
	r.stopPurge = r.startPurge(ctx, clocks.SystemClock())
	logs.InfoContext(ctx, "요청을 받는다", logs.Any("listen", r.service.Addr()), logs.Any("admin_listen", r.admin.Addr()))
	return nil
}

// Finalize 는 HTTP 서버 → 주기 정리 → 저장소의 순서로 정리한다. 앞 단계가 실패해도 다음 단계를 실행한다.
func (r *Runner) Finalize(ctx context.Context) {
	r.shuttingDown.Store(true)
	for _, srv := range []*httpx.Server{r.service, r.admin} {
		if srv == nil {
			continue
		}
		if err := srv.Shutdown(ctx); err != nil {
			logs.ErrorContext(ctx, "http server shutdown", logs.Any("error", err.Error()))
		}
	}
	if r.stopPurge != nil {
		r.stopPurge()
	}
	if r.entries != nil {
		if err := r.entries.Close(); err != nil {
			logs.ErrorContext(ctx, "항목 저장소 닫기", logs.Any("error", err.Error()))
		}
	}
	if r.tokens != nil {
		if err := r.tokens.Close(); err != nil {
			logs.ErrorContext(ctx, "Token 저장소 닫기", logs.Any("error", err.Error()))
		}
	}
	logs.InfoContext(ctx, "종료한다")
}
