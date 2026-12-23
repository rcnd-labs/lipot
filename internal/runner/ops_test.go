package runner

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/clocks"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
	"github.com/rcnd-labs/lipot/internal/server/httpx"
	"github.com/rcnd-labs/lipot/internal/service/auth"
	"github.com/rcnd-labs/lipot/internal/service/settings"
)

var start = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type ops struct {
	r              *Runner
	clk            *clocks.FakeClock
	service, admin string
	next           func() (*model.Snapshot, error) // 다음 재로딩의 결과
}

func newOps(t *testing.T) *ops {
	t.Helper()
	db, err := sqlite.OpenEntry(t.Context(), filepath.Join(t.TempDir(), "lipot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	o := &ops{clk: clocks.NewFakeClock(start)}
	o.r = newTestRunner(t, db, o.clk)
	first := testSnapshot()
	first.PurgeInterval = time.Minute
	o.r.Settings = settings.New(first, func() (*model.Snapshot, error) { return o.next() })
	if o.r.auth, err = auth.New(t.Context(), o.r.tokens, o.r.Settings, start); err != nil {
		t.Fatal(err)
	}
	serviceHandler, adminHandler := o.r.handlers(o.clk)
	s, a := httptest.NewServer(serviceHandler), httptest.NewServer(adminHandler)
	t.Cleanup(s.Close)
	t.Cleanup(a.Close)
	o.service, o.admin = s.URL, a.URL
	return o
}

func (o *ops) token(t *testing.T, service, app, instance string) string {
	t.Helper()
	return issueToken(t, o.service, service+"-key", app, instance).token(t)
}

func (o *ops) adminToken(t *testing.T) string {
	t.Helper()
	return issueToken(t, o.admin, "admin-key", "ops", "i1").token(t)
}

func call(t *testing.T, token, method, url, body string, headers ...string) reply {
	t.Helper()
	return send(t, method, url, body, append([]string{"Authorization", "Bearer " + token}, headers...)...)
}

func expectReply(t *testing.T, what string, got reply, status int, body string) {
	t.Helper()
	if got.status != status || !strings.Contains(got.body, body) {
		t.Errorf("%s: %d %s, want %d %s", what, got.status, got.body, status, body)
	}
}

func TestTouch(t *testing.T) {
	o := newOps(t)
	token := o.token(t, "svc", "app", "i1")
	base := o.service + "/v1/services/svc/entries/"
	expectReply(t, "생성", call(t, token, "PUT", base+"a", "v", "X-Entry-Ttl", "60"), 201, "")
	expectReply(t, "무제한 생성", call(t, token, "PUT", base+"forever", "v", "X-Entry-Ttl", "0"), 201, "")

	o.clk.Advance(30 * time.Second)
	res := call(t, token, "POST", base+"a/touch", "")
	expectReply(t, "저장된 TTL 로 연장", res, 200, "")
	if res.header.Get("X-Entry-Expires-At") != "2027-01-01T00:01:30Z" || res.header.Get("X-Entry-Version") != "1" {
		t.Errorf("연장: %s v%s", res.header.Get("X-Entry-Expires-At"), res.header.Get("X-Entry-Version"))
	}
	res = call(t, token, "POST", base+"a/touch", "", "X-Entry-Ttl", "600")
	if res.header.Get("X-Entry-Ttl") != "600" || res.header.Get("X-Entry-Expires-At") != "2027-01-01T00:10:30Z" {
		t.Errorf("TTL 지정: %s %s", res.header.Get("X-Entry-Ttl"), res.header.Get("X-Entry-Expires-At"))
	}
	for name, ttl := range map[string]string{"0": "0", "최대 초과": "86401", "문자": "x"} {
		expectReply(t, name, call(t, token, "POST", base+"a/touch", "", "X-Entry-Ttl", ttl), 400, `"code":"BAD_REQUEST"`)
	}
	expectReply(t, "무제한 항목", call(t, token, "POST", base+"forever/touch", ""), 400, `"code":"BAD_REQUEST"`)
	expectReply(t, "없는 항목", call(t, token, "POST", base+"none/touch", ""), 404, `"code":"ENTRY_NOT_FOUND"`)
	o.clk.Advance(time.Hour)
	expectReply(t, "만료된 항목", call(t, token, "POST", base+"a/touch", ""), 404, `"code":"ENTRY_NOT_FOUND"`)
}

func TestAdminApps(t *testing.T) {
	o := newOps(t)
	first := o.token(t, "svc", "app", "i1")
	second := o.token(t, "svc", "app", "i2")
	adminToken := o.adminToken(t)
	apps := o.admin + "/v1/admin/services/svc/apps"

	res := call(t, adminToken, "GET", apps, "")
	expectReply(t, "유효한 것", res, 200, `"instance_id":"i2","status":"active","key_id":"svc1"`)
	if strings.Contains(res.body, "i1") || strings.Contains(res.body, second) || strings.Contains(res.body, `"token"`) {
		t.Errorf("기본 목록: %s", res.body)
	}
	res = call(t, adminToken, "GET", apps+"?includeToken=true&includeInactive=true", "")
	expectReply(t, "전체", res, 200, `"status":"replaced"`)
	if !strings.Contains(res.body, first) || !strings.Contains(res.body, second) || res.header.Get("Cache-Control") != "no-store" {
		t.Error("includeToken 은 원문을 담고 저장하지 않게 한다")
	}

	expectReply(t, "잘못된 flag", call(t, adminToken, "GET", apps+"?includeToken=yes", ""), 400, `"code":"BAD_REQUEST"`)
	expectReply(t, "미등록 서비스", call(t, adminToken, "GET", o.admin+"/v1/admin/services/none/apps", ""), 403, `"code":"SERVICE_MISMATCH"`)
	expectReply(t, "서비스 Token", call(t, second, "GET", apps, ""), 403, `"code":"PERMISSION_DENIED"`)
	expectReply(t, "Token 없음", send(t, "GET", apps, ""), 401, `"code":"TOKEN_MISSING"`)
	expectReply(t, "서비스 포트에는 없음", call(t, adminToken, "GET", o.service+"/v1/admin/services/svc/apps", ""), 404, "")

	expectReply(t, "강제 폐기", call(t, adminToken, "DELETE", apps+"/app/token", ""), 204, "")
	// 교체 유예 중이던 Token 도 바로 막힌다.
	for _, token := range []string{first, second} {
		expectReply(t, "폐기 뒤", call(t, token, "GET", o.service+"/v1/services/svc/entries/a", ""), 401, `"code":"TOKEN_INVALID"`)
	}
	expectReply(t, "두 번 폐기", call(t, adminToken, "DELETE", apps+"/app/token", ""), 404, `"code":"APP_NOT_FOUND"`)
}

func TestAdminReload(t *testing.T) {
	o := newOps(t)
	token, adminToken := o.token(t, "svc", "app", "i1"), o.adminToken(t)
	url := o.admin + "/v1/admin/reload"

	o.next = func() (*model.Snapshot, error) { return nil, errors.New("broken file") }
	expectReply(t, "실패", call(t, adminToken, "POST", url, ""), 400, `"code":"CONFIG_INVALID"`)
	expectReply(t, "기존 설정 유지", call(t, token, "GET", o.service+"/v1/services/svc/entries/a", ""), 404, `"code":"ENTRY_NOT_FOUND"`)

	o.next = func() (*model.Snapshot, error) {
		s := testSnapshot()
		delete(s.Services, "svc")
		delete(s.KeyIndex, "svc1")
		s.ServiceKeys = s.ServiceKeys[1:]
		s.Server.Listen = ":9"
		return s, nil
	}
	expectReply(t, "반영", call(t, adminToken, "POST", url, ""), 200, `"warnings":["server 항목`)
	expectReply(t, "지운 서비스의 Token", call(t, token, "GET", o.service+"/v1/services/svc/entries/a", ""), 401, `"code":"TOKEN_INVALID"`)
	expectReply(t, "지운 서비스의 Key", issueToken(t, o.service, "svc-key", "app", "i1"), 401, `"code":"API_KEY_INVALID"`)

	o.next = func() (*model.Snapshot, error) { return testSnapshot(), nil }
	expectReply(t, "경고 없음", call(t, adminToken, "POST", url, ""), 200, `{"warnings":[]}`)
}

func TestPurge(t *testing.T) {
	o := newOps(t)
	token := o.token(t, "svc", "app", "i1")
	other := o.token(t, "other", "app", "i1")
	adminToken := o.adminToken(t)
	base := o.service + "/v1/services/svc/entries/"
	call(t, token, "PUT", base+"short", "v", "X-Entry-Ttl", "60")
	call(t, token, "PUT", base+"long", "v", "X-Entry-Ttl", "7200")
	url := o.admin + "/v1/admin/purge"

	expectReply(t, "지울 것 없음", call(t, adminToken, "POST", url, ""), 200, `{"entries_deleted":0,"tokens_deleted":0}`)
	o.clk.Advance(time.Minute)
	expectReply(t, "만료 항목", call(t, adminToken, "POST", url, `{"removed_services":false}`), 200, `{"entries_deleted":1,"tokens_deleted":0}`)
	expectReply(t, "잘못된 본문", call(t, adminToken, "POST", url, "x"), 400, `"code":"BAD_REQUEST"`)

	// 만료된 Token 은 유효기간(2시간)만큼 더 남겨 TOKEN_EXPIRED 로 답한다.
	o.clk.Advance(3 * time.Hour)
	adminToken = o.adminToken(t)
	expectReply(t, "만료 직후 정리", call(t, adminToken, "POST", url, ""), 200, `"tokens_deleted":0`)
	expectReply(t, "만료 응답", call(t, token, "GET", base+"long", ""), 401, `"code":"TOKEN_EXPIRED"`)
	o.clk.Advance(2 * time.Hour)
	adminToken = o.adminToken(t)
	// svc, other 의 Token 과 처음의 admin Token
	expectReply(t, "오래된 Token", call(t, adminToken, "POST", url, ""), 200, `"tokens_deleted":3`)
	expectReply(t, "지운 뒤", call(t, token, "GET", base+"long", ""), 401, `"code":"TOKEN_INVALID"`)

	// 설정에서 지운 서비스의 항목은 요청했을 때만 지운다.
	other = o.token(t, "other", "app", "i1")
	expectReply(t, "다른 서비스의 항목", call(t, other, "PUT", o.service+"/v1/services/other/entries/kept", "v"), 201, "")
	o.next = func() (*model.Snapshot, error) {
		s := testSnapshot()
		delete(s.Services, "other")
		return s, nil
	}
	expectReply(t, "재로딩", call(t, adminToken, "POST", o.admin+"/v1/admin/reload", ""), 200, "")
	expectReply(t, "남긴다", call(t, adminToken, "POST", url, ""), 200, `"entries_deleted":0`)
	expectReply(t, "지운다", call(t, adminToken, "POST", url, `{"removed_services":true}`), 200, `"entries_deleted":1`)
}

func TestPurgeLoop(t *testing.T) {
	o := newOps(t)
	token := o.token(t, "svc", "app", "i1")
	call(t, token, "PUT", o.service+"/v1/services/svc/entries/short", "v", "X-Entry-Ttl", "30")
	count := func() int {
		stats, err := o.r.entries.Stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return stats.Entries["svc"]
	}
	waiting := func() {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); o.clk.Waiters() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("주기를 기다리지 않는다")
			}
		}
	}

	stop := o.r.startPurge(t.Context(), o.clk)
	waiting()
	if count() != 1 {
		t.Fatal("주기 전에는 남아 있다")
	}
	o.clk.Advance(time.Minute)
	waiting()
	if n := count(); n != 0 {
		t.Errorf("주기 정리 뒤 %d 건", n)
	}
	stop()
}

// 종료를 시작해도 받아 둔 요청은 끝까지 처리하고 저장한 뒤 닫는다.
func TestFinalizeWaitsForRequests(t *testing.T) {
	o := newOps(t)
	handler, adminHandler := o.r.handlers(o.clk)
	var err error
	started := make(chan struct{})
	watched := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			close(started)
		}
		handler.ServeHTTP(w, r)
	})
	if o.r.service, err = httpx.Start(t.Context(), "127.0.0.1:0", watched, func() {}); err != nil {
		t.Fatal(err)
	}
	if o.r.admin, err = httpx.Start(t.Context(), "127.0.0.1:0", adminHandler, func() {}); err != nil {
		t.Fatal(err)
	}
	o.r.stopPurge = o.r.startPurge(t.Context(), o.clk)
	base := "http://" + o.r.service.Addr()
	token := issueToken(t, base, "svc-key", "app", "i1").token(t)

	body, send := io.Pipe()
	req, err := http.NewRequestWithContext(t.Context(), "PUT", base+"/v1/services/svc/entries/slow", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	status := make(chan int, 1)
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			status <- 0
			return
		}
		_ = res.Body.Close()
		status <- res.StatusCode
	}()
	_, _ = send.Write([]byte("half"))
	<-started // 서버가 요청을 받았다

	finished := make(chan struct{})
	go func() {
		o.r.Finalize(context.Background())
		close(finished)
	}()
	select {
	case <-finished:
		t.Fatal("처리 중인 요청을 기다리지 않았다")
	case <-time.After(100 * time.Millisecond):
	}
	_, _ = send.Write([]byte("-done"))
	_ = send.Close()
	if got := <-status; got != http.StatusCreated {
		t.Errorf("처리 중이던 요청: %d", got)
	}
	<-finished
}

func TestMetrics(t *testing.T) {
	o := newOps(t)
	token := o.token(t, "svc", "app", "i1")
	adminToken := o.adminToken(t)
	base := o.service + "/v1/services/svc/entries/"
	call(t, token, "PUT", base+"secret-key-name", "v", "X-Entry-Ttl", "1")
	call(t, token, "GET", base+"secret-key-name", "")
	call(t, "nope", "GET", base+"secret-key-name", "")
	send(t, "GET", o.service+"/nowhere", "")
	o.next = func() (*model.Snapshot, error) { return nil, errors.New("broken") }
	call(t, adminToken, "POST", o.admin+"/v1/admin/reload", "")
	o.clk.Advance(time.Minute)
	call(t, adminToken, "POST", o.admin+"/v1/admin/purge", "")

	res := send(t, "GET", o.admin+"/metrics", "") // 인증 없이 읽는다
	expectReply(t, "지표", res, 200, "# TYPE lipot_requests_total counter")
	for _, line := range []string{
		`lipot_requests_total{api="PutEntry",status="201"} 1`,
		`lipot_requests_total{api="GetEntry",status="200"} 1`,
		`lipot_requests_total{api="GetEntry",status="401"} 1`,
		`lipot_requests_total{api="unknown",status="404"} 1`,
		`lipot_request_duration_seconds_count{api="PutEntry"} 1`,
		`lipot_request_duration_seconds_bucket{api="PutEntry",le="+Inf"} 1`,
		`lipot_token_issued_total{kind="service"} 1`,
		`lipot_token_issued_total{kind="admin"} 1`,
		`lipot_auth_failures_total{code="TOKEN_INVALID"} 1`,
		`lipot_config_reload_total{result="fail"} 1`,
		`lipot_purge_deleted_total{kind="entry"} 1`,
	} {
		if !strings.Contains(res.body, line+"\n") {
			t.Errorf("지표에 없다: %s\n%s", line, res.body)
		}
	}
	for _, secret := range []string{"secret-key-name", token, adminToken} {
		if strings.Contains(res.body, secret) {
			t.Error("지표에 키나 Token 이 있다")
		}
	}
	expectReply(t, "서비스 포트에는 없음", send(t, "GET", o.service+"/metrics", ""), 404, "")
}
