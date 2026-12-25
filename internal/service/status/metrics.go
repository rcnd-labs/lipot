// Package status 는 운영 지표를 모으고 Prometheus 텍스트 형식으로 내보낸다. HTTP 를 모른다.
package status

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// buckets 는 지연 히스토그램의 상한(초)이다.
var buckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.03, 0.05, 0.1, 0.25, 0.5, 1, 2.5}

type histogram struct {
	counts []uint64 // buckets 와 같은 순서이며 누적하지 않은 값
	count  uint64
	sum    float64
}

// Request 는 요청 하나의 결과이다. API 는 등록한 API 이름이며 Key, 경로 같은 값은 담지 않는다.
type Request struct {
	API     string
	Status  int
	Code    model.Code
	Kind    model.TokenKind // 호출 주체의 Token 종류
	Latency time.Duration
}

type labels struct{ a, b string }

// Metrics 는 프로세스의 지표이다. 0 값을 그대로 쓸 수 없고 New 로 만든다.
type Metrics struct {
	mu       sync.Mutex
	requests map[labels]uint64 // api, status
	latency  map[string]*histogram
	issued   map[string]uint64       // Token 종류
	authFail map[string]uint64       // 오류 코드
	reloads  map[string]uint64       // ok, fail
	purged   map[string]uint64       // entry, token
	stores   map[labels]uint64       // store, op
	cache    func() model.CacheStats // 조회 캐시를 쓰지 않으면 nil
}

func New() *Metrics {
	return &Metrics{
		requests: map[labels]uint64{}, latency: map[string]*histogram{}, issued: map[string]uint64{},
		authFail: map[string]uint64{}, reloads: map[string]uint64{}, stores: map[labels]uint64{},
		purged: map[string]uint64{"entry": 0, "token": 0},
	}
}

var authCodes = []model.Code{
	model.CodeAPIKeyInvalid, model.CodeTokenMissing, model.CodeTokenInvalid, model.CodeTokenExpired,
	model.CodeTokenReplaced, model.CodePermissionDenied, model.CodeServiceMismatch,
}

// SetCache 는 조회 캐시의 지표를 읽는 함수를 둔다. 요청을 받기 전에 부른다.
func (m *Metrics) SetCache(stats func() model.CacheStats) { m.cache = stats }

// Observe 는 요청의 결과를 센다.
func (m *Metrics) Observe(r Request) {
	if r.API == "" {
		r.API = "unknown" // 등록하지 않은 경로
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.requests[labels{r.API, strconv.Itoa(r.Status)}]++
	h := m.latency[r.API]
	if h == nil {
		h = &histogram{counts: make([]uint64, len(buckets))}
		m.latency[r.API] = h
	}
	seconds := r.Latency.Seconds()
	if i, _ := slices.BinarySearch(buckets, seconds); i < len(buckets) {
		h.counts[i]++
	}
	h.count++
	h.sum += seconds

	if slices.Contains(authCodes, r.Code) {
		m.authFail[string(r.Code)]++
	}
	switch r.API {
	case "IssueToken":
		if r.Status == 200 {
			m.issued[string(r.Kind)]++
		}
	case "ReloadConfig":
		// 인증에서 거부한 요청은 재로딩이 아니다.
		switch {
		case r.Status == 200:
			m.reloads["ok"]++
		case r.Code == model.CodeConfigInvalid:
			m.reloads["fail"]++
		}
	}
}

// Purged 는 정리로 지운 수를 더한다.
func (m *Metrics) Purged(entries, tokens int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.purged["entry"] += uint64(entries)
	m.purged["token"] += uint64(tokens)
}

// storeError 는 저장소 연산의 실패를 센다. 없음·충돌처럼 업무 결과인 오류는 세지 않는다.
func (m *Metrics) storeError(store, op string, err error) {
	if err == nil {
		return
	}
	switch model.CodeOf(err) {
	case model.CodeStoreUnavailable, model.CodeInternal:
		m.mu.Lock()
		defer m.mu.Unlock()
		m.stores[labels{store, op}]++
	}
}

// EntryCounter 는 서비스별 저장 항목 수를 주는 것이다.
type EntryCounter interface {
	Stats(ctx context.Context) (model.EntryStats, error)
}

// Write 는 지표를 Prometheus 텍스트 형식으로 쓴다. entries 는 조회 시점의 저장 항목 수를 읽는다.
func (m *Metrics) Write(ctx context.Context, w io.Writer, entries EntryCounter) error {
	stats, err := entries.Stats(ctx)
	if err != nil {
		return err
	}
	head := func(name, kind, help string) {
		_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	}
	head("lipot_entries", "gauge", "Stored entries, including expired ones not yet purged.")
	for _, id := range slices.Sorted(maps.Keys(stats.Entries)) {
		_, _ = fmt.Fprintf(w, "lipot_entries{service_id=%q} %d\n", id, stats.Entries[id])
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	counter := func(name, help, label string, values map[string]uint64) {
		head(name, "counter", help)
		for _, k := range slices.Sorted(maps.Keys(values)) {
			_, _ = fmt.Fprintf(w, "%s{%s=%q} %d\n", name, label, k, values[k])
		}
	}
	pairs := func(name, help, a, b string, values map[labels]uint64) {
		head(name, "counter", help)
		keys := slices.SortedFunc(maps.Keys(values), func(x, y labels) int {
			return cmpStrings(x.a, y.a, x.b, y.b)
		})
		for _, k := range keys {
			_, _ = fmt.Fprintf(w, "%s{%s=%q,%s=%q} %d\n", name, a, k.a, b, k.b, values[k])
		}
	}
	pairs("lipot_requests_total", "Handled requests.", "api", "status", m.requests)

	const duration = "lipot_request_duration_seconds"
	head(duration, "histogram", "Time to handle a request in the server.")
	for _, api := range slices.Sorted(maps.Keys(m.latency)) {
		h := m.latency[api]
		var total uint64
		for i, le := range buckets {
			total += h.counts[i]
			_, _ = fmt.Fprintf(w, "%s_bucket{api=%q,le=%q} %d\n", duration, api, strconv.FormatFloat(le, 'g', -1, 64), total)
		}
		_, _ = fmt.Fprintf(w, "%s_bucket{api=%q,le=\"+Inf\"} %d\n", duration, api, h.count)
		_, _ = fmt.Fprintf(w, "%s_sum{api=%q} %g\n%s_count{api=%q} %d\n", duration, api, h.sum, duration, api, h.count)
	}

	counter("lipot_token_issued_total", "Issued tokens.", "kind", m.issued)
	counter("lipot_auth_failures_total", "Requests rejected by authentication or permission.", "code", m.authFail)
	counter("lipot_config_reload_total", "Configuration reloads.", "result", m.reloads)
	counter("lipot_purge_deleted_total", "Records deleted by purge.", "kind", m.purged)
	pairs("lipot_store_errors_total", "Failed store operations.", "store", "op", m.stores)
	if m.cache != nil {
		c := m.cache()
		for _, v := range []struct {
			name, kind, help string
			value            int64
		}{
			{"lipot_read_cache_hits_total", "counter", "Reads served from the cache.", int64(c.Hits)},
			{"lipot_read_cache_misses_total", "counter", "Reads not found in the cache.", int64(c.Misses)},
			{"lipot_read_cache_evictions_total", "counter", "Entries evicted for space.", int64(c.Evictions)},
			{"lipot_read_cache_bytes", "gauge", "Estimated size of cached entries.", c.Bytes},
			{"lipot_read_cache_items", "gauge", "Cached entries.", int64(c.Items)},
		} {
			head(v.name, v.kind, v.help)
			_, _ = fmt.Fprintf(w, "%s %d\n", v.name, v.value)
		}
	}
	return nil
}

func cmpStrings(a1, b1, a2, b2 string) int {
	switch {
	case a1 < b1:
		return -1
	case a1 > b1:
		return 1
	case a2 < b2:
		return -1
	case a2 > b2:
		return 1
	}
	return 0
}
