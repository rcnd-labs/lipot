package auth

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
)

var t0 = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

type settings struct{ s *model.Snapshot }

func (s *settings) Current() *model.Snapshot { return s.s }

func snapshot(keyEnabled bool) *model.Snapshot {
	k1 := model.APIKey{ID: "k1", Secret: "svc-secret", Enabled: keyEnabled}
	off := model.APIKey{ID: "off", Secret: "off-secret"}
	admin := model.APIKey{ID: "adm", Secret: "admin-secret", Enabled: true}
	return &model.Snapshot{
		TokenTTL: time.Hour, ReplacedGrace: time.Minute,
		Services:    map[string]*model.Service{"svc": {ID: "svc", MaxApps: 1}},
		ServiceKeys: []model.ServiceKey{{Key: k1, ServiceID: "svc"}, {Key: off, ServiceID: "svc"}},
		AdminKeys:   []model.APIKey{admin},
		KeyIndex: map[string]model.ServiceKey{
			"k1": {Key: k1, ServiceID: "svc"}, "off": {Key: off, ServiceID: "svc"}, "adm": {Key: admin},
		},
	}
}

func setup(t *testing.T) (*Authenticator, *settings, *sqlite.TokenStore) {
	t.Helper()
	db, err := sqlite.OpenToken(context.Background(), filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &settings{snapshot(true)}
	a, err := New(t.Context(), db, s, t0)
	if err != nil {
		t.Fatal(err)
	}
	return a, s, db
}

func code(err error) model.Code {
	if err == nil {
		return ""
	}
	return model.CodeOf(err)
}

func TestIssueToken(t *testing.T) {
	a, _, _ := setup(t)
	for name, c := range map[string]struct {
		key, app, instance string
		kind               model.TokenKind
		want               model.Code
	}{
		"서비스":            {"svc-secret", "app", "i1", model.TokenService, ""},
		"admin":          {"admin-secret", "ops", "i1", model.TokenAdmin, ""},
		"없는 Key":         {"nope", "app", "i1", model.TokenService, model.CodeAPIKeyInvalid},
		"빈 Key":          {"", "app", "i1", model.TokenService, model.CodeAPIKeyInvalid},
		"꺼진 Key":         {"off-secret", "app", "i1", model.TokenService, model.CodeAPIKeyInvalid},
		"admin 을 서비스 포트": {"admin-secret", "ops", "i1", model.TokenService, model.CodeAPIKeyInvalid},
		"서비스를 admin 포트":  {"svc-secret", "app", "i1", model.TokenAdmin, model.CodeAPIKeyInvalid},
		"App ID 형식":      {"svc-secret", "a b", "i1", model.TokenService, model.CodeBadRequest},
		"인스턴스 ID 없음":     {"svc-secret", "app", "", model.TokenService, model.CodeBadRequest},
	} {
		r, err := a.IssueToken(t.Context(), c.key, c.app, c.instance, c.kind, t0)
		if code(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil && (len(r.Token) != 43 || !r.ExpiresAt.Equal(t0.Add(time.Hour))) {
			t.Errorf("%s: 길이 %d, 만료 %v", name, len(r.Token), r.ExpiresAt)
		}
	}
	_, err := a.IssueToken(t.Context(), "svc-secret", "second", "i1", model.TokenService, t0)
	if code(err) != model.CodeMaxAppsExceeded {
		t.Errorf("상한: %v", err)
	}
}

func TestAuthenticateStates(t *testing.T) {
	a, s, db := setup(t)
	issue := func(instance string, at time.Time) string {
		t.Helper()
		r, err := a.IssueToken(t.Context(), "svc-secret", "app", instance, model.TokenService, at)
		if err != nil {
			t.Fatal(err)
		}
		return r.Token
	}
	check := func(what, token string, at time.Time, want model.Code) {
		t.Helper()
		p, err := a.Authenticate(t.Context(), token, at)
		if code(err) != want {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
		if err == nil && (p.ServiceID != "svc" || p.AppID != "app" || p.KeyID != "k1") {
			t.Errorf("%s: %s %s", what, p, p.KeyID)
		}
	}

	first := issue("i1", t0)
	check("유효", first, t0.Add(time.Hour-time.Millisecond), "")
	check("만료 경계", first, t0.Add(time.Hour), model.CodeTokenExpired)
	check("없는 Token", "nope", t0, model.CodeTokenInvalid)

	second := issue("i2", t0.Add(time.Second))
	check("유예 중", first, t0.Add(30*time.Second), "")
	check("교체됨", first, t0.Add(time.Second+time.Minute), model.CodeTokenReplaced)
	check("원래 만료 뒤", first, t0.Add(time.Hour), model.CodeTokenExpired)

	third := issue("i2", t0.Add(2*time.Second))
	check("같은 인스턴스의 이전 Token", second, t0.Add(3*time.Second), model.CodeTokenInvalid)

	// 새로 뜬 프로세스는 저장된 상태를 그대로 판정한다.
	restarted, err := New(t.Context(), db, s, t0.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]model.Code{first: "", second: model.CodeTokenInvalid, third: ""} {
		if _, err := restarted.Authenticate(t.Context(), token, t0.Add(3*time.Second)); code(err) != want {
			t.Errorf("재기동: %v, want %q", err, want)
		}
	}

	// Key 를 끄거나 서비스를 지우면 저장된 Token 을 건드리지 않고 막힌다.
	s.s = snapshot(false)
	check("꺼진 Key", third, t0.Add(3*time.Second), model.CodeTokenInvalid)
	s.s = &model.Snapshot{}
	check("지운 서비스", third, t0.Add(3*time.Second), model.CodeTokenInvalid)
	s.s = snapshot(true)

	p, err := a.Authenticate(t.Context(), third, t0.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Revoke(t.Context(), p, t0.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	check("폐기", third, t0.Add(4*time.Second), model.CodeTokenInvalid)
}

func TestAuthorize(t *testing.T) {
	a := &Authenticator{}
	svc := model.Principal{Kind: model.TokenService, ServiceID: "svc"}
	admin := model.Principal{Kind: model.TokenAdmin}
	for _, c := range []struct {
		p       model.Principal
		group   Group
		service string
		want    model.Code
	}{
		{svc, GroupService, "svc", ""}, {svc, GroupService, "other", model.CodeServiceMismatch},
		{admin, GroupService, "svc", model.CodePermissionDenied}, {svc, GroupAdmin, "", model.CodePermissionDenied},
		{admin, GroupAdmin, "", ""}, {svc, GroupSelf, "", ""}, {admin, GroupSelf, "", ""},
	} {
		if err := a.Authorize(c.p, c.group, c.service); code(err) != c.want {
			t.Errorf("%s %d %q: %v", c.p, c.group, c.service, err)
		}
	}
}
