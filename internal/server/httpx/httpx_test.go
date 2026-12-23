package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rcnd-labs/rcnd-go/clocks"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

func TestWrap(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/{x}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("secret detail") })
	mux.HandleFunc("GET /wrapped", func(w http.ResponseWriter, r *http.Request) {
		Error(r.Context(), w, model.Wrap(model.CodeStoreUnavailable, "store unavailable", errors.New("secret detail")))
	})
	mux.HandleFunc("GET /plain", func(w http.ResponseWriter, r *http.Request) {
		Error(r.Context(), w, errors.New("secret detail"))
	})
	h := Wrap(clocks.SystemClock(), mux)

	for _, c := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/a/1", 204, ""},
		{"GET", "/none", 404, `"code":"BAD_REQUEST"`},
		{"PATCH", "/a/1", 405, `"code":"BAD_REQUEST"`},
		{"GET", "/a/..", 400, "invalid path"},
		{"GET", "//a/1", 400, "invalid path"},
		{"GET", "/panic", 500, `"code":"INTERNAL_ERROR"`},
		{"GET", "/wrapped", 503, `"code":"STORE_UNAVAILABLE"`},
		{"GET", "/plain", 500, `"message":"internal error"`},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))
		body, _ := io.ReadAll(rec.Body)
		if rec.Code != c.status || !strings.Contains(string(body), c.body) || strings.Contains(string(body), "secret") {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, body)
		}
		if rec.Header().Get(HeaderRequestID) == "" {
			t.Errorf("%s: 요청 ID 가 없다", c.path)
		}
		if c.status == 405 && rec.Header().Get("Allow") == "" {
			t.Error("Allow 헤더가 없다")
		}
	}

	for sent, kept := range map[string]bool{"abc-123": true, "a b\"": false, strings.Repeat("a", 65): false} {
		req := httptest.NewRequest("GET", "/a/1", nil)
		req.Header.Set(HeaderRequestID, sent)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Header().Get(HeaderRequestID); (got == sent) != kept {
			t.Errorf("요청 ID %q → %q", sent, got)
		}
	}
}

func TestHealth(t *testing.T) {
	var fail error
	h := HealthHandler(Health{AppID: "a", Version: "v"}, func(context.Context) error { return fail })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"ok","app_id":"a"`) {
		t.Errorf("정상: %d %s", rec.Code, rec.Body)
	}
	fail = errors.New("disk detail")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "disk") {
		t.Errorf("실패: %d %s", rec.Code, rec.Body)
	}
}
