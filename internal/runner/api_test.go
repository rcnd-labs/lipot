package runner

import (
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
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
	"github.com/rcnd-labs/lipot/internal/service/settings"
)

type reply struct {
	status int
	header http.Header
	body   string
}

// 조립한 핸들러와 sqlite 로 생성 → 조회 → 목록 → 갱신 → 삭제를 HTTP 로 실행한다. (M3 완료 기준)
func TestEntryAPI(t *testing.T) {
	db, err := sqlite.OpenEntry(t.Context(), filepath.Join(t.TempDir(), "lipot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clk := clocks.NewFakeClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	r := &Runner{entries: db, Version: "test", Settings: settings.New(&model.Snapshot{Services: map[string]*model.Service{
		"svc":   {ID: "svc", DefaultTTL: time.Hour, MaxTTL: 24 * time.Hour, MaxValueBytes: 16, MaxEntries: 100, AllowNoExpiry: true},
		"other": {ID: "other", DefaultTTL: time.Hour, MaxTTL: time.Hour, MaxValueBytes: 16, MaxEntries: 1},
	}}, nil)}
	service, admin := r.handlers(clk)
	srv := httptest.NewServer(service)
	t.Cleanup(srv.Close)

	call := func(method, path, body string, headers ...string) reply {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(headers); i += 2 {
			req.Header.Add(headers[i], headers[i+1])
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return reply{res.StatusCode, res.Header, string(b)}
	}
	expect := func(what string, got reply, status int, body string, headers ...string) {
		t.Helper()
		if got.status != status || !strings.Contains(got.body, body) {
			t.Errorf("%s: %d %s, want %d %s", what, got.status, got.body, status, body)
		}
		for i := 0; i < len(headers); i += 2 {
			if v := got.header.Get(headers[i]); v != headers[i+1] {
				t.Errorf("%s: %s = %q, want %q", what, headers[i], v, headers[i+1])
			}
		}
	}
	const base = "/v1/services/svc/entries"

	res := call("PUT", base+"/config:payment", "value-1", "X-Entry-Ttl", "0", "X-Entry-Tags", "team=billing,env=prod")
	expect("생성", res, 201, `{"key":"config:payment"}`, "Location", base+"/config:payment", "X-Entry-Version", "1",
		"X-Entry-Ttl", "0", "X-Entry-Expires-At", "", "X-Entry-Tags", "env=prod,team=billing", "X-Entry-Key", "config:payment")
	checksum := res.header.Get("X-Entry-Checksum")
	if len(checksum) != 8 {
		t.Errorf("체크섬: %q", checksum)
	}
	expect("중복 생성", call("PUT", base+"/config:payment", "x"), 409, `"code":"KEY_EXISTS"`)
	expect("조회", call("GET", base+"/config:payment", ""), 200, "value-1",
		"Content-Type", "application/octet-stream", "X-Entry-Checksum", checksum, "X-Entry-Version", "1")

	res = call("POST", base, "issued")
	expect("키 발급", res, 201, `"key":`, "X-Entry-Ttl", "3600", "X-Entry-Expires-At", "2027-01-01T01:00:00Z")
	issued := res.header.Get("X-Entry-Key")
	expect("발급한 키 조회", call("GET", base+"/"+issued, ""), 200, "issued")

	res = call("GET", base+"/config:payment/meta", "")
	expect("메타", res, 200, `"ttl_seconds":0,"value_size":7,"value_checksum":"`+checksum+`","tags":{"env":"prod","team":"billing"}}`)
	if strings.Contains(res.body, "expires_at") || strings.Contains(res.body, "created_by") {
		t.Errorf("없어야 하는 필드: %s", res.body)
	}

	for i := range 3 {
		call("PUT", base+"/session:"+string(rune('a'+i)), "s", "X-Entry-Tags", "env=dev")
	}
	var page struct {
		Entries    []struct{ Key string }
		NextCursor string `json:"next_cursor"`
	}
	list := func(query string) []string {
		t.Helper()
		res := call("GET", base+"?"+query, "")
		page.Entries, page.NextCursor = nil, ""
		if res.status != 200 || json.Unmarshal([]byte(res.body), &page) != nil {
			t.Fatalf("목록 %s: %d %s", query, res.status, res.body)
		}
		keys := []string{}
		for _, e := range page.Entries {
			keys = append(keys, e.Key)
		}
		return keys
	}
	if got := strings.Join(list("prefix=session:&limit=2"), " "); got != "session:a session:b" || page.NextCursor == "" {
		t.Errorf("첫 쪽: %s %q", got, page.NextCursor)
	}
	if got := strings.Join(list("prefix=session:&limit=2&cursor="+page.NextCursor), " "); got != "session:c" || page.NextCursor != "" {
		t.Errorf("둘째 쪽: %s %q", got, page.NextCursor)
	}
	if got := strings.Join(list("tag=env%3Dprod&tag=team%3Dbilling&prefix=config:"), " "); got != "config:payment" {
		t.Errorf("태그: %s", got)
	}
	expect("빈 목록", call("GET", base+"?prefix=none:", ""), 200, `{"entries":[],"next_cursor":""}`)
	for _, q := range []string{"", "?limit=10", "?prefix=", "?prefix=a&prefix=b", "?prefix=a&limit=x", "?tag=env", "?tag=a%3D1&tag=a%3D2"} {
		expect("목록 "+q, call("GET", base+q, ""), 400, `"code":"BAD_REQUEST"`)
	}

	expect("갱신", call("PUT", base+"/config:payment", "value-2", "X-Entry-Version", "1"), 200, "",
		"X-Entry-Version", "2", "X-Entry-Tags", "env=prod,team=billing")
	expect("지난 버전", call("PUT", base+"/config:payment", "value-3", "X-Entry-Version", "1"), 409, `"code":"VERSION_CONFLICT"`)
	expect("갱신 뒤 조회", call("GET", base+"/config:payment", ""), 200, "value-2")
	expect("태그 제거", call("PUT", base+"/config:payment", "value-2", "X-Entry-Version", "2", "X-Entry-Tags", ""), 200, "",
		"X-Entry-Version", "3", "X-Entry-Tags", "")

	for name, headers := range map[string][]string{
		"버전 0": {"X-Entry-Version", "0"}, "버전 문자": {"X-Entry-Version", "x"}, "빈 버전": {"X-Entry-Version", ""},
		"버전 두 번": {"X-Entry-Version", "3", "X-Entry-Version", "3"}, "TTL 음수": {"X-Entry-Ttl", "-1"},
		"TTL 문자": {"X-Entry-Ttl", "1h"}, "태그 형식": {"X-Entry-Tags", "env"}, "태그 중복": {"X-Entry-Tags", "a=1,a=2"},
	} {
		expect(name, call("PUT", base+"/config:payment", "v", headers...), 400, `"code":"BAD_REQUEST"`)
	}
	expect("POST 에 버전", call("POST", base, "v", "X-Entry-Version", "1"), 400, `"code":"BAD_REQUEST"`)
	expect("큰 값", call("PUT", base+"/big", strings.Repeat("a", 17)), 413, `"code":"VALUE_TOO_LARGE"`)
	expect("최대 크기", call("PUT", base+"/big", strings.Repeat("a", 16)), 201, "")
	expect("인코딩한 슬래시", call("PUT", base+"/a%2Fb", "v"), 400, `"code":"BAD_REQUEST"`)
	expect("미등록 서비스", call("GET", "/v1/services/none/entries/a", ""), 403, `"code":"SERVICE_MISMATCH"`)
	expect("다른 서비스", call("GET", "/v1/services/other/entries/config:payment", ""), 404, `"code":"ENTRY_NOT_FOUND"`)
	call("PUT", "/v1/services/other/entries/a", "v")
	expect("상한", call("PUT", "/v1/services/other/entries/b", "v"), 409, `"code":"MAX_ENTRIES_EXCEEDED"`)

	expect("삭제", call("DELETE", base+"/config:payment", ""), 204, "")
	expect("삭제 뒤 조회", call("GET", base+"/config:payment", ""), 404, `"code":"ENTRY_NOT_FOUND"`)
	expect("두 번 삭제", call("DELETE", base+"/config:payment", ""), 404, `"code":"ENTRY_NOT_FOUND"`)

	clk.Advance(time.Hour)
	expect("만료 뒤 조회", call("GET", base+"/session:a", ""), 404, `"code":"ENTRY_NOT_FOUND"`)

	expect("상태", call("GET", "/healthz", ""), 200, `"status":"ok"`)
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest("GET", base+"/a", nil))
	if rec.Code != 404 {
		t.Errorf("admin 포트의 항목 API: %d", rec.Code)
	}
	r.shuttingDown.Store(true)
	expect("종료 중", call("GET", "/healthz", ""), 503, `"code":"STORE_UNAVAILABLE"`)
}

func TestRequireLoopback(t *testing.T) {
	for listen, ok := range map[string]bool{
		"127.0.0.1:8080": true, "localhost:8080": true, "[::1]:8080": true,
		":8080": false, "0.0.0.0:8080": false, "10.0.0.1:8080": false, "[::]:8080": false, "bad": false,
	} {
		for _, s := range []model.ServerSettings{
			{Listen: listen, AdminListen: "127.0.0.1:1"}, {Listen: "127.0.0.1:1", AdminListen: listen},
		} {
			if err := requireLoopback(s); (err == nil) != ok {
				t.Errorf("%q: %v", listen, err)
			}
		}
	}
}
