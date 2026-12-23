package runner

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/clocks"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
	"github.com/rcnd-labs/lipot/internal/service/auth"
	"github.com/rcnd-labs/lipot/internal/service/settings"
)

func testSnapshot() *model.Snapshot {
	s := &model.Snapshot{TokenTTL: 2 * time.Hour, ReplacedGrace: time.Minute, KeyIndex: map[string]model.ServiceKey{}, Services: map[string]*model.Service{
		"svc":   {ID: "svc", DefaultTTL: time.Hour, MaxTTL: 24 * time.Hour, MaxValueBytes: 16, MaxEntries: 100, AllowNoExpiry: true, MaxApps: 2},
		"other": {ID: "other", DefaultTTL: time.Hour, MaxTTL: time.Hour, MaxValueBytes: 16, MaxEntries: 1, MaxApps: 2},
	}}
	for _, service := range []string{"svc", "other"} {
		k := model.ServiceKey{Key: model.APIKey{ID: service + "1", Secret: service + "-key", Enabled: true}, ServiceID: service}
		s.ServiceKeys = append(s.ServiceKeys, k)
		s.KeyIndex[k.Key.ID] = k
	}
	admin := model.APIKey{ID: "adm", Secret: "admin-key", Enabled: true}
	s.AdminKeys = []model.APIKey{admin}
	s.KeyIndex[admin.ID] = model.ServiceKey{Key: admin}
	return s
}

func newTestRunner(t *testing.T, entries store.EntryStore, clk clocks.Clock) *Runner {
	t.Helper()
	tokens, err := sqlite.OpenToken(t.Context(), filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tokens.Close() })
	r := &Runner{entries: entries, tokens: tokens, Version: "test", Settings: settings.New(testSnapshot(), nil)}
	if r.auth, err = auth.New(t.Context(), tokens, r.Settings, clk.Now()); err != nil {
		t.Fatal(err)
	}
	return r
}

func send(t *testing.T, method, url, body string, headers ...string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, res.Header, string(b)}
}

func issueToken(t *testing.T, base, key, app, instance string) reply {
	t.Helper()
	return send(t, "POST", base+"/v1/auth/token", `{"app_id":"`+app+`","instance_id":"`+instance+`"}`, "X-Api-Key", key)
}

func (r reply) token(t *testing.T) string {
	t.Helper()
	var body struct{ Token string }
	if r.status != 200 || json.Unmarshal([]byte(r.body), &body) != nil || body.Token == "" {
		t.Fatalf("Token 발급: %d %s", r.status, r.body)
	}
	return body.Token
}

// 발급 → 호출 → 교체 → 폐기를 두 포트에 HTTP 로 실행하고, 로그에 비밀 값이 없는지 확인한다.
func TestAuthAPI(t *testing.T) {
	logged := &syncBuffer{}
	captureLogs(t, logged)

	db, err := sqlite.OpenEntry(t.Context(), filepath.Join(t.TempDir(), "lipot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clk := clocks.NewFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	r := newTestRunner(t, db, clk)
	serviceHandler, adminHandler := r.handlers(clk)
	service, admin := httptest.NewServer(serviceHandler), httptest.NewServer(adminHandler)
	t.Cleanup(service.Close)
	t.Cleanup(admin.Close)

	expect := func(what string, got reply, status int, body string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.body, body) {
			t.Errorf("%s: %d %s, want %d %s", what, got.status, got.body, status, body)
		}
	}
	const path = "/v1/services/svc/entries/a"
	get := func(token string) reply {
		t.Helper()
		return send(t, "GET", service.URL+path, "", "Authorization", "Bearer "+token)
	}

	res := issueToken(t, service.URL, "svc-key", "app", "i1")
	first := res.token(t)
	expect("발급", res, 200, `"token_type":"Bearer","expires_at":"2027-01-01T02:00:00Z"`)
	if res.header.Get("Cache-Control") != "no-store" {
		t.Error("Token 응답은 저장하지 않게 한다")
	}
	adminToken := issueToken(t, admin.URL, "admin-key", "ops", "i1").token(t)

	expect("Token 없음", send(t, "GET", service.URL+path, ""), 401, `"code":"TOKEN_MISSING"`)
	for name, value := range map[string]string{"형식": "Basic abc", "빈 값": "Bearer ", "공백": "Bearer a b", "없는 Token": "Bearer nope"} {
		expect(name, send(t, "GET", service.URL+path, "", "Authorization", value), 401, `"code":"TOKEN_INVALID"`)
	}
	// 인증 전에는 본문의 크기나 서비스의 존재를 알려 주지 않는다.
	expect("인증 없는 큰 본문", send(t, "PUT", service.URL+path, strings.Repeat("a", 100)), 401, `"code":"TOKEN_MISSING"`)
	expect("인증 뒤 조회", get(first), 404, `"code":"ENTRY_NOT_FOUND"`)
	expect("admin Token 으로 service API", get(adminToken), 403, `"code":"PERMISSION_DENIED"`)
	expect("다른 서비스", send(t, "GET", service.URL+"/v1/services/other/entries/a", "", "Authorization", "Bearer "+first), 403, `"code":"SERVICE_MISMATCH"`)

	expect("없는 Key", issueToken(t, service.URL, "wrong-secret", "app", "i1"), 401, `"code":"API_KEY_INVALID"`)
	expect("Key 없음", send(t, "POST", service.URL+"/v1/auth/token", `{"app_id":"a","instance_id":"b"}`), 401, `"code":"API_KEY_INVALID"`)
	expect("admin Key 를 서비스 포트", issueToken(t, service.URL, "admin-key", "ops", "i1"), 401, `"code":"API_KEY_INVALID"`)
	expect("서비스 Key 를 admin 포트", issueToken(t, admin.URL, "svc-key", "app", "i1"), 401, `"code":"API_KEY_INVALID"`)
	for name, body := range map[string]string{"JSON 아님": "x", "큰 본문": `{"app_id":"` + strings.Repeat("a", 5000) + `"}`, "App ID 없음": `{}`} {
		expect(name, send(t, "POST", service.URL+"/v1/auth/token", body, "X-Api-Key", "svc-key"), 400, `"code":"BAD_REQUEST"`)
	}
	issueToken(t, service.URL, "svc-key", "app2", "i1").token(t)
	expect("App ID 상한", issueToken(t, service.URL, "svc-key", "app3", "i1"), 409, `"code":"MAX_APPS_EXCEEDED"`)

	second := issueToken(t, service.URL, "svc-key", "app", "i2").token(t)
	expect("유예 중", get(first), 404, "")
	clk.Advance(time.Minute)
	expect("교체됨", get(first), 401, `"code":"TOKEN_REPLACED"`)
	expect("새 Token", get(second), 404, "")

	expect("폐기", send(t, "DELETE", service.URL+"/v1/auth/token", "", "Authorization", "Bearer "+second), 204, "")
	expect("폐기 뒤", get(second), 401, `"code":"TOKEN_INVALID"`)
	expect("admin Token 폐기", send(t, "DELETE", admin.URL+"/v1/auth/token", "", "Authorization", "Bearer "+adminToken), 204, "")

	clk.Advance(2 * time.Hour)
	expect("만료", get(first), 401, `"code":"TOKEN_EXPIRED"`)

	out := logged.String()
	for _, secret := range []string{"svc-key", "admin-key", "wrong-secret", first, second, adminToken} {
		if strings.Contains(out, secret) {
			t.Errorf("로그에 비밀 값이 있다: %.8s…", secret)
		}
	}
	for _, needed := range []string{`"api":"IssueToken"`, `"api":"GetEntry"`, `"api":"RevokeToken"`, `"code":"TOKEN_REPLACED"`, `"app_id":"app"`, "App ID 중복이 의심된다"} {
		if !bytes.Contains([]byte(out), []byte(needed)) {
			t.Errorf("로그에 %s 가 없다", needed)
		}
	}
}
