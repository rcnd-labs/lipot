package storetest

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// OpenTokenStore 는 빈 저장소를 연다. reopen 은 저장소를 닫고 같은 데이터를 다시 연다.
type OpenTokenStore func(t *testing.T) (s store.TokenStore, reopen func() store.TokenStore)

const (
	tokenTTL = time.Hour
	grace    = time.Minute
)

// issue 는 svc 서비스(admin 이면 서비스 없음)의 Token 발급 요청이다.
func issue(token, app, instance string, at time.Time) model.IssueRequest {
	return model.IssueRequest{
		Record: model.TokenRecord{
			Token: token, Kind: model.TokenService, ServiceID: "svc", AppID: app, InstanceID: instance, KeyID: "key1",
			Status: model.TokenActive, IssuedAt: at, ExpiresAt: at.Add(tokenTTL), OrigExpiresAt: at.Add(tokenTTL),
		},
		MaxApps: 2, ReplacedGrace: grace, Now: at,
	}
}

// TokenStore 는 open 으로 연 구현체가 동작 규칙을 지키는지 확인한다.
func TokenStore(t *testing.T, open OpenTokenStore) {
	run := func(name string, fn func(t *testing.T, s store.TokenStore, reopen func() store.TokenStore)) {
		t.Run(name, func(t *testing.T) {
			s, reopen := open(t)
			fn(t, s, reopen)
		})
	}
	mustIssue := func(t *testing.T, s store.TokenStore, r model.IssueRequest) model.IssueResult {
		t.Helper()
		res, err := s.Issue(t.Context(), r)
		if err != nil {
			t.Fatalf("Issue %s: %v", r.Record.Token, err)
		}
		return res
	}
	get := func(t *testing.T, s store.TokenStore, token string) model.TokenRecord {
		t.Helper()
		rec, err := s.Get(t.Context(), token)
		if err != nil {
			t.Fatalf("Get %s: %v", token, err)
		}
		return rec
	}
	names := func(recs []model.TokenRecord) []string {
		out := []string{}
		for _, r := range recs {
			out = append(out, r.Token)
		}
		return out
	}
	list := func(t *testing.T, s store.TokenStore, all bool, at time.Time) []string {
		t.Helper()
		recs, err := s.ListApps(t.Context(), "svc", all, at)
		if err != nil {
			t.Fatal(err)
		}
		return names(recs)
	}

	run("발급과 조회", func(t *testing.T, s store.TokenStore, reopen func() store.TokenStore) {
		req := issue("t1", "app", "i1", Now)
		res := mustIssue(t, s, req)
		if len(res.Replaced) != 0 || res.Issued.Token != "t1" {
			t.Errorf("Issue: %d", len(res.Replaced))
		}
		s = reopen()
		got := get(t, s, "t1")
		if got != req.Record {
			t.Errorf("저장한 값이 다르다: %s %s %s %v", got.Status, got.InstanceID, got.KeyID, got.ExpiresAt)
		}
		_, err := s.Get(t.Context(), "none")
		want(t, "없는 Token", err, model.ErrTokenNotFound)
		if err := s.Ping(t.Context()); err != nil {
			t.Errorf("Ping: %v", err)
		}
	})

	run("같은 인스턴스의 재로그인은 기존 것을 폐기", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("t1", "app", "i1", Now))
		res := mustIssue(t, s, issue("t2", "app", "i1", Now.Add(time.Second)))
		if len(res.Replaced) != 1 || res.Replaced[0].Token != "t1" || res.Replaced[0].Status != model.TokenRevoked {
			t.Fatalf("Replaced: %d", len(res.Replaced))
		}
		if got := get(t, s, "t1"); got.Status != model.TokenRevoked {
			t.Errorf("상태: %s", got.Status)
		}
	})

	run("다른 인스턴스의 로그인은 유예 뒤 만료", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("t1", "app", "i1", Now))
		at := Now.Add(time.Second)
		res := mustIssue(t, s, issue("t2", "app", "i2", at))
		got := get(t, s, "t1")
		if got.Status != model.TokenReplaced || !got.ExpiresAt.Equal(at.Add(grace)) || !got.ReplacedAt.Equal(at) ||
			!got.OrigExpiresAt.Equal(Now.Add(tokenTTL)) {
			t.Errorf("교체: %s %v %v", got.Status, got.ExpiresAt, got.ReplacedAt)
		}
		if len(res.Replaced) != 1 || res.Replaced[0] != got {
			t.Error("Replaced 는 저장한 값과 같아야 한다")
		}
		// 남은 시간이 유예보다 짧으면 만료시각을 늘리지 않는다.
		late := at.Add(tokenTTL - time.Second)
		mustIssue(t, s, issue("t3", "app", "i3", late))
		if got := get(t, s, "t2"); got.Status != model.TokenReplaced || !got.ExpiresAt.Equal(at.Add(tokenTTL)) {
			t.Errorf("유예가 만료를 늘렸다: %s %v", got.Status, got.ExpiresAt)
		}
	})

	run("App ID 상한", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("a1", "a", "i1", Now))
		mustIssue(t, s, issue("b1", "b", "i1", Now))
		_, err := s.Issue(t.Context(), issue("c1", "c", "i1", Now))
		want(t, "상한", err, model.ErrMaxAppsExceeded)
		_, err = s.Get(t.Context(), "c1")
		want(t, "거부한 Token 은 없다", err, model.ErrTokenNotFound)
		mustIssue(t, s, issue("a2", "a", "i2", Now)) // 등록된 App ID 는 영향이 없다

		admin := issue("x1", "ops", "i1", Now)
		admin.Record.Kind, admin.Record.ServiceID, admin.MaxApps = model.TokenAdmin, "", 0
		mustIssue(t, s, admin)

		other := issue("o1", "c", "i1", Now)
		other.Record.ServiceID = "other"
		mustIssue(t, s, other)

		// 만료된 App ID 는 세지 않고, 돌아올 때는 새 App ID 로 확인한다.
		after := Now.Add(tokenTTL)
		mustIssue(t, s, issue("c2", "c", "i1", after))
		mustIssue(t, s, issue("d1", "d", "i1", after))
		_, err = s.Issue(t.Context(), issue("a3", "a", "i2", after))
		want(t, "만료된 App ID 의 재로그인", err, model.ErrMaxAppsExceeded)
	})

	run("폐기", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("t1", "app", "i1", Now))
		if err := s.Revoke(t.Context(), "t1", Now); err != nil {
			t.Fatal(err)
		}
		if got := get(t, s, "t1"); got.Status != model.TokenRevoked {
			t.Errorf("상태: %s", got.Status)
		}
		want(t, "없는 Token", s.Revoke(t.Context(), "none", Now), model.ErrTokenNotFound)
	})

	run("App ID 폐기는 유예 중인 것도 폐기", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("t1", "app", "i1", Now))
		mustIssue(t, s, issue("t2", "app", "i2", Now.Add(time.Second)))
		mustIssue(t, s, issue("u1", "keep", "i1", Now))
		recs, err := s.RevokeApp(t.Context(), model.TokenService, "svc", "app", Now.Add(2*time.Second))
		if err != nil || !slices.Equal(names(recs), []string{"t1", "t2"}) || recs[0].Status != model.TokenRevoked {
			t.Fatalf("RevokeApp: %v %v", names(recs), err)
		}
		for token, status := range map[string]model.TokenStatus{"t1": model.TokenRevoked, "t2": model.TokenRevoked, "u1": model.TokenActive} {
			if got := get(t, s, token); got.Status != status {
				t.Errorf("%s: %s", token, got.Status)
			}
		}
		_, err = s.RevokeApp(t.Context(), model.TokenService, "svc", "app", Now.Add(2*time.Second))
		want(t, "남은 것이 없음", err, model.ErrAppNotFound)
		_, err = s.RevokeApp(t.Context(), model.TokenService, "svc", "keep", Now.Add(tokenTTL))
		want(t, "만료된 것만 있음", err, model.ErrAppNotFound)
	})

	run("목록과 적재와 정리", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		mustIssue(t, s, issue("b1", "b", "i1", Now))
		mustIssue(t, s, issue("a1", "a", "i1", Now))
		mustIssue(t, s, issue("a2", "a", "i2", Now.Add(time.Second)))
		if got := list(t, s, false, Now.Add(2*time.Second)); !slices.Equal(got, []string{"a2", "b1"}) {
			t.Errorf("유효한 것: %v", got)
		}
		if got := list(t, s, true, Now.Add(2*time.Second)); !slices.Equal(got, []string{"a1", "a2", "b1"}) {
			t.Errorf("전체: %v", got)
		}
		if err := s.Revoke(t.Context(), "b1", Now); err != nil {
			t.Fatal(err)
		}
		recs, err := s.LoadActive(t.Context(), Now.Add(2*time.Second))
		got := names(recs)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, []string{"a1", "a2"}) {
			t.Errorf("적재: %v %v", got, err)
		}
		// 원래 만료시각 전에는 교체된 것도 남긴다.
		if n, err := s.PurgeExpired(t.Context(), Now.Add(tokenTTL-time.Second), 10); n != 0 || err != nil {
			t.Errorf("이른 정리: %d %v", n, err)
		}
		for _, wantN := range []int{2, 1, 0} {
			if n, err := s.PurgeExpired(t.Context(), Now.Add(tokenTTL+time.Second), 2); n != wantN || err != nil {
				t.Errorf("정리: %d %v, want %d", n, err, wantN)
			}
		}
	})

	run("동시 발급 뒤 유효한 Token 은 하나", func(t *testing.T, s store.TokenStore, _ func() store.TokenStore) {
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Go(func() {
				if _, err := s.Issue(t.Context(), issue(fmt.Sprint("t", i), "app", fmt.Sprint("i", i), Now)); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if got := list(t, s, false, Now); len(got) != 1 {
			t.Errorf("유효한 Token: %v", got)
		}
	})
}
