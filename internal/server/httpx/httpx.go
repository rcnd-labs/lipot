// Package httpx 는 두 서버가 함께 쓰는 HTTP 구성(미들웨어, 오류 응답, 상태 확인, 서버 시작과 종료)이다.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/clocks"
	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

const (
	readHeaderTimeout = 5 * time.Second
	readWriteTimeout  = 30 * time.Second
	idleTimeout       = 120 * time.Second
	healthTimeout     = time.Second

	// HeaderRequestID 는 요청을 추적하는 값이다.
	HeaderRequestID = "X-Request-Id"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

var statuses = map[model.Code]int{
	model.CodeBadRequest:         http.StatusBadRequest,
	model.CodeConfigInvalid:      http.StatusBadRequest,
	model.CodeAPIKeyInvalid:      http.StatusUnauthorized,
	model.CodeTokenMissing:       http.StatusUnauthorized,
	model.CodeTokenInvalid:       http.StatusUnauthorized,
	model.CodeTokenExpired:       http.StatusUnauthorized,
	model.CodeTokenReplaced:      http.StatusUnauthorized,
	model.CodePermissionDenied:   http.StatusForbidden,
	model.CodeServiceMismatch:    http.StatusForbidden,
	model.CodeEntryNotFound:      http.StatusNotFound,
	model.CodeAppNotFound:        http.StatusNotFound,
	model.CodeVersionConflict:    http.StatusConflict,
	model.CodeKeyExists:          http.StatusConflict,
	model.CodeMaxEntriesExceeded: http.StatusConflict,
	model.CodeMaxAppsExceeded:    http.StatusConflict,
	model.CodeValueTooLarge:      http.StatusRequestEntityTooLarge,
	model.CodeInternal:           http.StatusInternalServerError,
	model.CodeStoreUnavailable:   http.StatusServiceUnavailable,
}

type errorBody struct {
	Code    model.Code `json:"code"`
	Message string     `json:"message"`
}

// JSON 은 v 를 JSON 응답으로 보낸다.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Error 는 오류를 상태 코드와 JSON 본문으로 보낸다. 500·503 의 원인은 로그에만 남긴다.
func Error(ctx context.Context, w http.ResponseWriter, err error) {
	code := model.CodeOf(err)
	status, ok := statuses[code]
	if !ok {
		code, status = model.CodeInternal, http.StatusInternalServerError
	}
	info(ctx).code = code
	message := "internal error"
	if e, ok := errors.AsType[*model.Error](err); ok && code != model.CodeInternal {
		message = e.Message
	}
	if status >= http.StatusInternalServerError {
		logs.ErrorContext(ctx, "요청 처리 실패", logs.Any("code", string(code)), logs.Any("error", err.Error()))
	}
	JSON(w, status, errorBody{Code: code, Message: message})
}

// Wrap 은 mux 앞에 공통 처리를 둔다. 요청 ID 와 시각을 정하고, 패닉을 복구하고,
// 없는 경로와 메서드도 오류 JSON 으로 답하고, 요청마다 로그 한 줄을 남긴다.
func Wrap(clk clocks.Clock, mux *http.ServeMux, observers ...Observer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(HeaderRequestID)
		if !requestIDPattern.MatchString(id) {
			id = ""
		}
		ctx := ctxs.WithRequestID(r.Context(), id)
		started := clk.Now()
		ctx = context.WithValue(ctx, infoKey{}, &requestInfo{now: started.UTC()})
		r = r.WithContext(ctx)
		rw := &responseWriter{ResponseWriter: w}
		w = rw
		w.Header().Set(HeaderRequestID, ctxs.RequestID(ctx))
		defer func() { finish(ctx, r, rw.status, clk.Now().Sub(started), observers) }()

		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				logs.ErrorContext(ctx, "handler panic", logs.Any("panic", fmt.Sprint(rec)), logs.Any("stack", string(debug.Stack())))
				Error(ctx, w, model.NewError(model.CodeInternal, "internal error"))
			}
		}()
		serve(mux, w, r)
	})
}

// serve 는 정리되지 않은 경로를 거부한다. (mux 가 다른 경로로 돌려보내지 않게 함)
func serve(mux *http.ServeMux, w http.ResponseWriter, r *http.Request) {
	p := r.URL.EscapedPath()
	if clean := path.Clean(p); clean != p && clean+"/" != p {
		Error(r.Context(), w, model.NewError(model.CodeBadRequest, "invalid path"))
		return
	}
	h, pattern := mux.Handler(r)
	if pattern != "" {
		mux.ServeHTTP(w, r)
		return
	}
	// 등록하지 않은 경로(404)와 메서드(405)의 상태를 얻어 JSON 으로 바꾼다.
	rec := &statusRecorder{header: http.Header{}, status: http.StatusNotFound}
	h.ServeHTTP(rec, r)
	if allow := rec.header.Get("Allow"); allow != "" {
		w.Header().Set("Allow", allow)
	}
	info(r.Context()).code = model.CodeBadRequest
	JSON(w, rec.status, errorBody{Code: model.CodeBadRequest, Message: strings.ToLower(http.StatusText(rec.status))})
}

type statusRecorder struct {
	header http.Header
	status int
}

func (s *statusRecorder) Header() http.Header         { return s.header }
func (s *statusRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (s *statusRecorder) WriteHeader(status int)      { s.status = status }

// Health 는 상태 확인의 응답이다.
type Health struct {
	Status     string `json:"status"`
	AppID      string `json:"app_id"`
	InstanceID string `json:"instance_id"`
	Version    string `json:"version"`
}

// HealthHandler 는 check 가 성공하면 info 를 답한다. 실패의 원인은 로그에만 남긴다.
func HealthHandler(info Health, check func(context.Context) error) http.HandlerFunc {
	info.Status = "ok"
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
		defer cancel()
		if err := check(ctx); err != nil {
			Error(r.Context(), w, model.Wrap(model.CodeStoreUnavailable, "unavailable", err))
			return
		}
		JSON(w, http.StatusOK, info)
	}
}

// Server 는 시작한 HTTP 서버이다.
type Server struct {
	srv  *http.Server
	addr net.Addr
}

// Start 는 포트를 열고 요청을 받기 시작한다. 서버가 비정상으로 끝나면 onFail 을 부른다.
// 요청의 context 는 ctx 의 값만 이어받는다. (종료 신호에서 진행 중인 요청이 끊기지 않게 함)
func Start(ctx context.Context, listen string, h http.Handler, onFail func()) (*Server, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", listen)
	if err != nil {
		return nil, fmt.Errorf("httpx: listen %s: %w", listen, err)
	}
	base := context.WithoutCancel(ctx)
	// TLS 없이 HTTP/2 (h2c) 도 받는다. Cloud Run 은 h2c 로 연결해야 HTTP/1 의 요청 수 제한이 없다.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	s := &Server{addr: ln.Addr(), srv: &http.Server{
		Handler:           h,
		Protocols:         protocols,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readWriteTimeout,
		WriteTimeout:      readWriteTimeout,
		IdleTimeout:       idleTimeout,
		BaseContext:       func(net.Listener) context.Context { return base },
	}}
	go func() {
		if err := s.srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			logs.ErrorContext(base, "http server failed", logs.Any("error", err.Error()))
			onFail()
		}
	}()
	return s, nil
}

// Addr 는 열린 주소이다.
func (s *Server) Addr() string { return s.addr.String() }

// Shutdown 은 새 요청을 받지 않고 진행 중인 요청을 기다린다. ctx 가 끝나면 남은 연결을 끊는다.
func (s *Server) Shutdown(ctx context.Context) error {
	if err := s.srv.Shutdown(ctx); err != nil {
		return errors.Join(err, s.srv.Close())
	}
	return nil
}
