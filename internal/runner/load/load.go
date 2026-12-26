// Package load 는 lipot 서버에 부하를 주고 지연과 처리량을 잰다.
package load

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Config 는 부하 시험 하나의 설정이다.
type Config struct {
	URL      string // 서비스 포트 주소
	Service  string
	APIKey   string
	Headers  http.Header
	Keys     int         // 미리 채워 두고 조회·갱신하는 항목 수
	Size     int         // 값 크기(바이트)
	Sizes    []SizeRange // 있으면 Size 대신 이 분포를 쓴다
	HotOps   int         // 조회·갱신의 HotOps% 가 키의 HotKeys% 에 몰린다. 0 이면 고르게 고른다
	HotKeys  int
	Conns    int           // 동시 연결(작업자) 수
	Rate     int           // 초당 요청 수. 0 이면 응답을 받는 대로 보낸다
	Duration time.Duration // 측정 시간
	Read     int           // 조회:갱신:생성의 비율
	Update   int
	Create   int
	TTL      int  // 채우기와 생성에 주는 TTL(초). 0 이면 서비스의 기본값
	Prefill  bool // 측정 전에 Keys 건을 만든다
	HTTP2    bool // HTTP/2 만 쓴다
}

func (c Config) validate() error {
	switch {
	case c.URL == "" || c.Service == "" || c.APIKey == "":
		return errors.New("url, service, API Key 가 필요하다")
	case c.Keys <= 0 || c.Size < 0 || c.Conns <= 0 || c.Rate < 0 || c.TTL < 0 || c.Duration <= 0:
		return errors.New("keys, conns, duration 은 양수이고 size, rate, ttl 은 0 이상이어야 한다")
	case c.Read < 0 || c.Update < 0 || c.Create < 0 || c.Read+c.Update+c.Create == 0:
		return errors.New("mix 는 0 이상이고 합이 1 이상이어야 한다")
	}
	return nil
}

const (
	opRead = iota
	opUpdate
	opCreate
	opCount
)

var opNames = [opCount]string{"조회", "갱신", "생성"}

type sample struct {
	latencies []time.Duration
	bySize    [][]time.Duration // 값 크기 구간별 지연 (분포를 쓸 때)
	failures  map[string]int    // 상태 코드 또는 "network"
}

func key(i int) string { return fmt.Sprintf("load:%08d", i) }

type runner struct {
	cfg      Config
	client   *client
	value    []byte
	versions []atomic.Int64 // 0 이면 아직 모른다
	lookups  atomic.Int64   // 갱신하기 전에 버전을 알려고 한 조회 수
}

// ttlHeader 는 TTL 을 지정했을 때 더할 요청 헤더이다.
func (r *runner) ttlHeader() []string {
	if r.cfg.TTL == 0 {
		return nil
	}
	return []string{"X-Entry-Ttl", strconv.Itoa(r.cfg.TTL)}
}

// busy 는 잠시 뒤 다시 보내면 되는 응답이다. (앞단의 요청 제한)
func busy(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable
}

// Run 은 cfg 의 부하를 주고 결과를 out 에 쓴다. ctx 가 끝나면 그때까지의 결과를 쓴다.
func Run(ctx context.Context, cfg Config, out io.Writer) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	r := &runner{cfg: cfg, client: newClient(cfg), value: make([]byte, cfg.valueCap()), versions: make([]atomic.Int64, cfg.Keys)}
	_, _ = rand.Read(r.value)
	if err := r.client.login(ctx, cfg.APIKey); err != nil {
		return err
	}
	if cfg.Prefill {
		started := time.Now()
		if err := r.prefill(ctx); err != nil {
			return err
		}
		fmt.Fprintf(out, "채우기 %d건 %.1fs\n", cfg.Keys, time.Since(started).Seconds())
	}
	samples, elapsed := r.measure(ctx)
	r.report(out, samples, elapsed)
	return nil
}

// prefill 은 Keys 건을 만든다. 이미 있는 키는 그대로 둔다.
func (r *runner) prefill(ctx context.Context) error {
	var next atomic.Int64
	var failed atomic.Pointer[error]
	var wg sync.WaitGroup
	for range min(r.cfg.Conns, 64) {
		wg.Go(func() {
			for failed.Load() == nil && ctx.Err() == nil {
				i := int(next.Add(1) - 1)
				if i >= r.cfg.Keys {
					return
				}
				value := r.value[:r.cfg.keySize(i)]
				status, version, _, err := r.client.do(ctx, http.MethodPut, r.client.base+"/"+key(i), value, r.ttlHeader()...)
				for attempt := 1; err == nil && busy(status) && attempt <= 20; attempt++ {
					time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
					status, version, _, err = r.client.do(ctx, http.MethodPut, r.client.base+"/"+key(i), value, r.ttlHeader()...)
				}
				switch {
				case err != nil:
					failed.Store(&err)
				case status == http.StatusCreated:
					r.versions[i].Store(version)
				case status != http.StatusConflict:
					err = fmt.Errorf("채우기 실패: status %d", status)
					failed.Store(&err)
				}
			}
		})
	}
	wg.Wait()
	if err := failed.Load(); err != nil {
		return *err
	}
	return ctx.Err()
}

func (r *runner) pick() int {
	n := mrand.IntN(r.cfg.Read + r.cfg.Update + r.cfg.Create)
	switch {
	case n < r.cfg.Read:
		return opRead
	case n < r.cfg.Read+r.cfg.Update:
		return opUpdate
	}
	return opCreate
}

// request 는 요청 하나를 보낸다. failure 는 성공이면 빈 값이고, size 는 주고받은 값의 크기,
// extra 는 지연에서 뺄 준비 시간이다.
func (r *runner) request(ctx context.Context, op int) (failure string, size int, extra time.Duration) {
	i := r.cfg.pickKey()
	var status int
	var err error
	switch op {
	case opRead:
		var version int64
		var body []byte
		status, version, body, err = r.client.do(ctx, http.MethodGet, r.client.base+"/"+key(i), nil)
		size = len(body)
		if status == http.StatusOK {
			r.versions[i].Store(version)
		}
	case opUpdate:
		version := r.versions[i].Load()
		if version == 0 { // 버전을 모르면 먼저 읽는다
			started := time.Now()
			status, version, _, err = r.client.do(ctx, http.MethodGet, r.client.base+"/"+key(i), nil)
			extra = time.Since(started)
			r.lookups.Add(1)
			if err != nil || status != http.StatusOK {
				break
			}
		}
		var next int64
		size = r.cfg.keySize(i)
		status, next, _, err = r.client.do(ctx, http.MethodPut, r.client.base+"/"+key(i), r.value[:size], "X-Entry-Version", strconv.FormatInt(version, 10))
		switch status {
		case http.StatusOK:
			r.versions[i].Store(next)
		case http.StatusConflict: // 다른 작업자가 먼저 바꿨다
			r.versions[i].Store(0)
		}
	case opCreate:
		size = r.cfg.sizeFor(mrand.Uint64())
		status, _, _, err = r.client.do(ctx, http.MethodPost, r.client.base, r.value[:size], r.ttlHeader()...)
	}
	switch {
	case err != nil:
		return "network", size, extra
	case status >= 300:
		return strconv.Itoa(status), size, extra
	}
	return "", size, extra
}

// measure 는 Duration 동안 요청을 보낸다. Rate 가 있으면 지연은 보내려던 시각부터 잰다.
// (서버가 밀려 늦게 보낸 요청의 대기 시간이 빠지지 않게 함)
func (r *runner) measure(ctx context.Context) ([][opCount]sample, time.Duration) {
	var slot atomic.Int64
	results := make([][opCount]sample, r.cfg.Conns)
	started := time.Now()
	end := started.Add(r.cfg.Duration)
	var wg sync.WaitGroup
	for w := range r.cfg.Conns {
		wg.Go(func() {
			res := &results[w]
			for ctx.Err() == nil {
				from := time.Now()
				if r.cfg.Rate > 0 {
					from = started.Add(time.Duration(float64(slot.Add(1)-1) / float64(r.cfg.Rate) * float64(time.Second)))
				}
				if !from.Before(end) {
					return
				}
				if wait := time.Until(from); wait > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(wait):
					}
				}
				op := r.pick()
				failure, size, extra := r.request(context.WithoutCancel(ctx), op)
				s := &res[op]
				if failure == "" {
					latency := time.Since(from) - extra
					s.latencies = append(s.latencies, latency)
					if len(r.cfg.Sizes) > 0 {
						if s.bySize == nil {
							s.bySize = make([][]time.Duration, len(r.cfg.Sizes))
						}
						b := r.cfg.bucket(size)
						s.bySize[b] = append(s.bySize[b], latency)
					}
					continue
				}
				if s.failures == nil {
					s.failures = map[string]int{}
				}
				s.failures[failure]++
			}
		})
	}
	wg.Wait()
	return results, time.Since(started)
}

// percentile 은 정렬한 값의 p(0~100) 백분위(nearest-rank)이다.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(float64(len(sorted))*p/100+0.9999999) - 1
	return sorted[max(0, min(rank, len(sorted)-1))]
}

func (r *runner) report(out io.Writer, results [][opCount]sample, elapsed time.Duration) {
	value := fmt.Sprintf("%d B", r.cfg.Size)
	if len(r.cfg.Sizes) > 0 {
		value = "분포"
	}
	hot := "고르게"
	if r.cfg.HotOps > 0 {
		hot = fmt.Sprintf("%d%% 가 키 %d%% 에", r.cfg.HotOps, r.cfg.HotKeys)
	}
	fmt.Fprintf(out, "동시 %d, 목표 %d req/s(0 은 제한 없음), 값 %s, 키 선택 %s, 비율 %d:%d:%d, %.1fs\n",
		r.cfg.Conns, r.cfg.Rate, value, hot, r.cfg.Read, r.cfg.Update, r.cfg.Create, elapsed.Seconds())
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	total := 0
	for op, name := range opNames {
		var latencies []time.Duration
		failures := map[string]int{}
		for i := range results {
			latencies = append(latencies, results[i][op].latencies...)
			for k, v := range results[i][op].failures {
				failures[k] += v
			}
		}
		if len(latencies) == 0 && len(failures) == 0 {
			continue
		}
		slices.Sort(latencies)
		total += len(latencies)
		fmt.Fprintf(out, "%s  성공 %d  %.0f/s  p50 %.2fms  p95 %.2fms  p99 %.2fms  p99.9 %.2fms  최대 %.2fms  실패 %v\n",
			name, len(latencies), float64(len(latencies))/elapsed.Seconds(),
			ms(percentile(latencies, 50)), ms(percentile(latencies, 95)), ms(percentile(latencies, 99)), ms(percentile(latencies, 99.9)), ms(percentile(latencies, 100)), failures)
		for b, size := range r.cfg.Sizes {
			var group []time.Duration
			for i := range results {
				if results[i][op].bySize != nil {
					group = append(group, results[i][op].bySize[b]...)
				}
			}
			slices.Sort(group)
			fmt.Fprintf(out, "  %s %d~%dB  성공 %d  p50 %.2fms  p99 %.2fms\n",
				name, size.Min, size.Max, len(group), ms(percentile(group, 50)), ms(percentile(group, 99)))
		}
	}
	fmt.Fprintf(out, "합계  %.0f/s  (버전 확인용 조회 %d건 별도, HTTP/%d)\n", float64(total)/elapsed.Seconds(), r.lookups.Load(), r.client.proto.Load())
}
