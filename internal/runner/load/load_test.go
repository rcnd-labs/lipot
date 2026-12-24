package load

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	var v []time.Duration
	for i := range 100 {
		v = append(v, time.Duration(i+1))
	}
	for p, want := range map[float64]time.Duration{50: 50, 95: 95, 99: 99, 100: 100} {
		if got := percentile(v, p); got != want {
			t.Errorf("p%v = %d, want %d", p, got, want)
		}
	}
	if percentile(nil, 99) != 0 || percentile(v[:1], 50) != 1 {
		t.Error("빈 값과 한 개")
	}
}

func TestParse(t *testing.T) {
	values := map[string]string{}
	for _, f := range flags {
		values[f.key] = f.def
	}
	values["load.service"], values["load.api_key"], values["load.id_token"] = "svc", "k", "tok"
	get := func(key string) string { return values[key] }
	cfg, err := parse(get)
	if err != nil || cfg.validate() != nil || cfg.Read != 70 || cfg.Create != 10 || cfg.Headers.Get("X-Serverless-Authorization") != "Bearer tok" {
		t.Fatalf("기본값: %+v %v", cfg.Read, err)
	}
	for key, bad := range map[string]string{"load.conns": "x", "load.mix": "1:2", "load.duration": "10", "load.prefill": "y"} {
		old := values[key]
		values[key] = bad
		if _, err := parse(get); err == nil {
			t.Errorf("%s=%s 는 오류여야 한다", key, bad)
		}
		values[key] = old
	}
}

// 가짜 서버로 채우기, 측정, 결과 출력을 확인한다. 실제 서버와의 확인은 실행 파일로 한다.
func TestRun(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/token" {
			_, _ = w.Write([]byte(`{"token":"t"}`))
			return
		}
		mu.Lock()
		requests[r.Method]++
		mu.Unlock()
		w.Header().Set("X-Entry-Version", "1")
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodPut && r.Header.Get("X-Entry-Version") == "":
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()

	var out strings.Builder
	err := Run(t.Context(), Config{URL: srv.URL, Service: "svc", APIKey: "k", Keys: 5, Size: 8, Conns: 4, Rate: 200,
		Duration: 500 * time.Millisecond, Read: 1, Update: 1, Create: 1, Prefill: true}, &out)
	if err != nil {
		t.Fatal(err)
	}
	total := requests["GET"] + requests["PUT"] + requests["POST"] - 5
	if total != 100 {
		t.Errorf("200 req/s 로 0.5초 = 100 건, 실제 %d", total)
	}
	for _, want := range []string{"채우기 5건", "조회  성공", "갱신  성공", "실패 map[500:", "p99"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("결과에 %q 가 없다:\n%s", want, out.String())
		}
	}
}

// 갱신 전의 버전 확인 조회는 갱신의 지연에 넣지 않고, 채우기는 429 를 다시 보낸다.
func TestLookupAndRetry(t *testing.T) {
	var mu sync.Mutex
	first := true
	var ttl []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/token" {
			_, _ = w.Write([]byte(`{"token":"t"}`))
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			time.Sleep(200 * time.Millisecond)
			w.Header().Set("X-Entry-Version", "1")
			return
		}
		if first {
			first = false
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		ttl = append(ttl, r.Header.Get("X-Entry-Ttl"))
		if r.Header.Get("X-Entry-Version") == "" {
			w.WriteHeader(http.StatusConflict) // 이미 있는 키
		}
	}))
	defer srv.Close()

	var out strings.Builder
	err := Run(t.Context(), Config{URL: srv.URL, Service: "svc", APIKey: "k", Keys: 1, Conns: 1, Rate: 2,
		Duration: 400 * time.Millisecond, Update: 1, TTL: 7, Prefill: true}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(ttl) == 0 || ttl[0] != "7" {
		t.Errorf("TTL 헤더: %v", ttl)
	}
	if !strings.Contains(out.String(), "버전 확인용 조회 1건") {
		t.Errorf("결과:\n%s", out.String())
	}
	var p50 float64
	line := out.String()[strings.Index(out.String(), "p50 ")+4:]
	if _, err := fmt.Sscanf(line, "%fms", &p50); err != nil || p50 >= 150 {
		t.Errorf("갱신 지연에 조회가 들어갔다: %v %v", p50, err)
	}
}
