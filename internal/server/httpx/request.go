package httpx

import (
	"context"
	"net/http"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// requestInfo 는 요청 하나를 처리하며 채워 요청 로그에 남기는 값이다. 값, Key, Token 은 담지 않는다.
type requestInfo struct {
	now       time.Time
	api       string
	serviceID string
	principal model.Principal
	code      model.Code
	valueSize int
}

type infoKey struct{}

func info(ctx context.Context) *requestInfo {
	if i, ok := ctx.Value(infoKey{}).(*requestInfo); ok {
		return i
	}
	return &requestInfo{}
}

// Now 는 요청을 받은 시각이다. 한 요청 안에서는 같은 값을 쓴다.
func Now(ctx context.Context) time.Time { return info(ctx).now }

// Principal 은 인증한 호출 주체이다. 인증이 없는 API 에서는 빈 값이다.
func Principal(ctx context.Context) model.Principal { return info(ctx).principal }

// SetValueSize 는 요청 로그에 남길 값의 크기이다.
func SetValueSize(ctx context.Context, n int) { info(ctx).valueSize = n }

// Named 는 요청 로그에 쓸 API 이름을 정한다.
func Named(api string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i := info(r.Context())
		i.api, i.serviceID = api, r.PathValue("serviceId")
		h(w, r)
	}
}

// Outcome 은 처리를 마친 요청의 결과이다.
type Outcome struct {
	API     string
	Status  int
	Code    model.Code
	Kind    model.TokenKind
	Latency time.Duration
}

// Observer 는 요청을 마칠 때마다 불린다.
type Observer func(Outcome)

func finish(ctx context.Context, r *http.Request, status int, latency time.Duration, observers []Observer) {
	i := info(ctx)
	logRequest(ctx, r, status, latency)
	for _, observe := range observers {
		observe(Outcome{API: i.api, Status: status, Code: i.code, Kind: i.principal.Kind, Latency: latency})
	}
}

func logRequest(ctx context.Context, r *http.Request, status int, latency time.Duration) {
	i := info(ctx)
	logs.InfoContext(ctx, "request",
		logs.Any("api", i.api), logs.Any("method", r.Method), logs.Any("path", r.URL.EscapedPath()),
		logs.Any("service_id", i.serviceID), logs.Any("app_id", i.principal.AppID), logs.Any("instance_id", i.principal.InstanceID),
		logs.Any("status", status), logs.Any("code", string(i.code)),
		logs.Any("latency_ms", float64(latency.Microseconds())/1000), logs.Any("value_size", i.valueSize))
}

// responseWriter 는 보낸 상태 코드를 기억한다.
type responseWriter struct {
	http.ResponseWriter
	status int
}

func (w *responseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
