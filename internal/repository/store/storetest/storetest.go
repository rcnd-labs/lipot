// Package storetest 는 모든 Store 구현체에 똑같이 실행하는 테스트이다.
package storetest

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// Now 는 테스트가 쓰는 기준 시각이다.
var Now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

// OpenEntryStore 는 빈 저장소를 연다. reopen 은 저장소를 닫고 같은 데이터를 다시 연다.
// 마지막에 연 저장소의 닫기는 t.Cleanup 으로 등록한다.
type OpenEntryStore func(t *testing.T) (s store.EntryStore, reopen func() store.EntryStore)

// req 는 svc 서비스의 TTL 1분 생성 요청이다.
func req(key string) model.CreateRequest {
	return model.CreateRequest{
		ServiceID: "svc", Key: key, Value: []byte("v"), ValueChecksum: 7, TTL: time.Minute,
		MaxEntries: 1000, Now: Now, CreatedBy: model.Actor{AppID: "app", InstanceID: "i1"},
	}
}

func update(key string, version int64) model.UpdateRequest {
	return model.UpdateRequest{
		ServiceID: "svc", Key: key, ExpectedVersion: version, Value: []byte("new"), ValueChecksum: 9,
		ApplyExpiry: true, UpdatedBy: model.Actor{AppID: "app2", InstanceID: "i2"}, Now: Now.Add(time.Second),
	}
}

func create(t *testing.T, s store.EntryStore, r model.CreateRequest) model.EntryMeta {
	t.Helper()
	meta, err := s.Create(t.Context(), r)
	if err != nil {
		t.Fatalf("Create %s: %v", r.Key, err)
	}
	return meta
}

func want(t *testing.T, what string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Errorf("%s: err=%v, want %v", what, err, target)
	}
}

func same(t *testing.T, got, expected model.EntryMeta) {
	t.Helper()
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", expected) {
		t.Errorf("meta가 다르다\n got %+v\nwant %+v", got, expected)
	}
}

// EntryStore 는 구현체가 지켜야 하는 동작을 확인한다.
func EntryStore(t *testing.T, open OpenEntryStore) {
	run := func(name string, fn func(t *testing.T, s store.EntryStore, reopen func() store.EntryStore)) {
		t.Run(name, func(t *testing.T) {
			s, reopen := open(t)
			fn(t, s, reopen)
		})
	}
	type reopenFn = func() store.EntryStore

	run("생성한 값·정보·태그를 조회한다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		r := req("config:a")
		r.Tags = map[string]string{"env": "dev", "이름": "값 \"따옴표\""}
		meta := create(t, s, r)
		expected := model.EntryMeta{
			ServiceID: "svc", Key: "config:a", Version: 1, CreatedAt: Now, UpdatedAt: Now,
			ExpiresAt: Now.Add(time.Minute), TTL: time.Minute, ValueSize: 1, ValueChecksum: 7,
			Tags: r.Tags, CreatedBy: r.CreatedBy, UpdatedBy: r.CreatedBy,
		}
		same(t, meta, expected)
		got, err := s.Get(t.Context(), "svc", "config:a", Now)
		if err != nil || !bytes.Equal(got.Value, r.Value) {
			t.Fatalf("Get: %q %v", got.Value, err)
		}
		same(t, got.Meta, expected)
		only, err := s.GetMeta(t.Context(), "svc", "config:a", Now)
		if err != nil {
			t.Fatal(err)
		}
		same(t, only, expected)
	})

	run("빈 값과 태그 없음", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		r := req("a")
		r.Value = nil
		create(t, s, r)
		got, err := s.Get(t.Context(), "svc", "a", Now)
		if err != nil || len(got.Value) != 0 || got.Meta.Tags != nil || got.Meta.ValueSize != 0 {
			t.Errorf("Get: %+v %v", got, err)
		}
	})

	run("다른 서비스와 만료시각에는 없다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		create(t, s, req("a"))
		_, err := s.Get(t.Context(), "other", "a", Now)
		want(t, "다른 서비스", err, model.ErrEntryNotFound)
		if _, err := s.Get(t.Context(), "svc", "a", Now.Add(time.Minute-time.Millisecond)); err != nil {
			t.Errorf("만료 직전: %v", err)
		}
		_, err = s.Get(t.Context(), "svc", "a", Now.Add(time.Minute))
		want(t, "만료시각 Get", err, model.ErrEntryNotFound)
		_, err = s.GetMeta(t.Context(), "svc", "a", Now.Add(time.Minute))
		want(t, "만료시각 GetMeta", err, model.ErrEntryNotFound)
		want(t, "만료시각 Delete", s.Delete(t.Context(), "svc", "a", Now.Add(time.Minute)), model.ErrEntryNotFound)
		other := req("a")
		other.ServiceID = "other"
		create(t, s, other)
	})

	run("키는 유효한 동안 하나이고 만료·삭제 뒤에는 버전 1 로 다시 만든다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		r := req("a")
		r.Tags = map[string]string{"old": "1"}
		create(t, s, r)
		_, err := s.Create(t.Context(), req("a"))
		want(t, "유효한 키", err, model.ErrKeyExists)
		if _, err := s.Update(t.Context(), update("a", 1)); err != nil {
			t.Fatal(err)
		}
		again := req("a")
		again.Now = Now.Add(2 * time.Minute)
		if meta := create(t, s, again); meta.Version != 1 || meta.Tags != nil {
			t.Errorf("만료 뒤 생성: %+v", meta)
		}
		if err := s.Delete(t.Context(), "svc", "a", again.Now); err != nil {
			t.Fatal(err)
		}
		_, err = s.Get(t.Context(), "svc", "a", again.Now)
		want(t, "삭제 뒤 조회", err, model.ErrEntryNotFound)
		want(t, "두 번 삭제", s.Delete(t.Context(), "svc", "a", again.Now), model.ErrEntryNotFound)
		if meta := create(t, s, again); meta.Version != 1 {
			t.Errorf("삭제 뒤 버전: %d", meta.Version)
		}
		assertCount(t, s, "svc", 1)
	})

	run("갱신은 버전이 같을 때만 하고 버전을 1 올린다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		r := req("a")
		r.Tags = map[string]string{"env": "dev"}
		create(t, s, r)
		_, err := s.Update(t.Context(), update("a", 2))
		want(t, "버전 불일치", err, model.ErrVersionConflict)
		if got, _ := s.Get(t.Context(), "svc", "a", Now); got.Meta.Version != 1 || string(got.Value) != "v" {
			t.Errorf("불일치 뒤 저장값: %+v", got)
		}
		meta, err := s.Update(t.Context(), update("a", 1))
		if err != nil {
			t.Fatal(err)
		}
		at := Now.Add(time.Second)
		same(t, meta, model.EntryMeta{
			ServiceID: "svc", Key: "a", Version: 2, CreatedAt: Now, UpdatedAt: at, ExpiresAt: at.Add(time.Minute),
			TTL: time.Minute, ValueSize: 3, ValueChecksum: 9, Tags: r.Tags,
			CreatedBy: r.CreatedBy, UpdatedBy: model.Actor{AppID: "app2", InstanceID: "i2"},
		})
		u := update("a", 2)
		u.Tags = &map[string]string{"k": "2"}
		u.TTL = time.Hour
		meta, err = s.Update(t.Context(), u)
		if err != nil || meta.Version != 3 || meta.TTL != time.Hour || !maps.Equal(meta.Tags, *u.Tags) {
			t.Errorf("태그·TTL 교체: %+v %v", meta, err)
		}
		u = update("a", 3)
		u.Tags, u.ApplyExpiry, u.TTL = &map[string]string{}, false, time.Second
		kept := meta.ExpiresAt
		meta, err = s.Update(t.Context(), u)
		if err != nil || meta.Tags != nil || !meta.ExpiresAt.Equal(kept) || meta.TTL != time.Hour {
			t.Errorf("만료를 두고 태그 제거: %+v %v", meta, err)
		}
		late := update("a", 4)
		late.Now = Now.Add(2 * time.Hour)
		_, err = s.Update(t.Context(), late)
		want(t, "만료 뒤 갱신", err, model.ErrEntryNotFound)
		_, err = s.Update(t.Context(), update("none", 1))
		want(t, "없는 키 갱신", err, model.ErrEntryNotFound)
	})

	run("같은 버전으로 동시에 갱신하면 하나만 성공한다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		create(t, s, req("a"))
		var ok, conflict atomic.Int32
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				_, err := s.Update(t.Context(), update("a", 1))
				switch {
				case err == nil:
					ok.Add(1)
				case errors.Is(err, model.ErrVersionConflict):
					conflict.Add(1)
				default:
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if ok.Load() != 1 || conflict.Load() != 31 {
			t.Errorf("성공 %d, 충돌 %d", ok.Load(), conflict.Load())
		}
	})

	run("동시에 처리한 요청 가운데 실패한 것은 다른 요청에 영향이 없다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		create(t, s, req("dup"))
		var wg sync.WaitGroup
		for i := range 100 {
			wg.Go(func() {
				if i%2 == 0 {
					_, err := s.Create(t.Context(), req("dup"))
					want(t, "중복", err, model.ErrKeyExists)
					return
				}
				if _, err := s.Create(t.Context(), req(fmt.Sprintf("k%03d", i))); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		assertCount(t, s, "svc", 51)
	})

	run("touch 는 만료시각과 TTL 만 바꾼다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		before := create(t, s, req("a"))
		at := Now.Add(30 * time.Second)
		meta, err := s.Touch(t.Context(), model.TouchRequest{ServiceID: "svc", Key: "a", Now: at})
		if err != nil {
			t.Fatal(err)
		}
		expected := before
		expected.ExpiresAt = at.Add(time.Minute)
		same(t, meta, expected)
		meta, err = s.Touch(t.Context(), model.TouchRequest{ServiceID: "svc", Key: "a", TTL: time.Hour, Now: at})
		if err != nil || meta.TTL != time.Hour || !meta.ExpiresAt.Equal(at.Add(time.Hour)) || meta.Version != 1 {
			t.Errorf("TTL 지정: %+v %v", meta, err)
		}
		if got, err := s.Get(t.Context(), "svc", "a", at); err != nil || string(got.Value) != "v" {
			t.Errorf("값: %q %v", got.Value, err)
		}
		_, err = s.Touch(t.Context(), model.TouchRequest{ServiceID: "svc", Key: "a", Now: at.Add(2 * time.Hour)})
		want(t, "만료 뒤 touch", err, model.ErrEntryNotFound)
	})

	run("무제한 항목", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		r := req("a")
		r.TTL = 0
		if meta := create(t, s, r); meta.TTL != 0 || !meta.ExpiresAt.IsZero() {
			t.Errorf("생성: %+v", meta)
		}
		far := Now.Add(100 * 365 * 24 * time.Hour)
		if _, err := s.Get(t.Context(), "svc", "a", far); err != nil {
			t.Errorf("조회: %v", err)
		}
		_, err := s.Touch(t.Context(), model.TouchRequest{ServiceID: "svc", Key: "a", Now: Now})
		want(t, "touch", err, model.ErrNoExpiryEntry)
		u := update("a", 1)
		u.TTL = time.Hour
		_, err = s.Update(t.Context(), u)
		want(t, "TTL 을 주는 갱신", err, model.ErrNoExpiryEntry)
		if meta, err := s.Update(t.Context(), update("a", 1)); err != nil || !meta.ExpiresAt.IsZero() || meta.Version != 2 {
			t.Errorf("TTL 없는 갱신: %+v %v", meta, err)
		}
		if n, err := s.PurgeExpired(t.Context(), far, 100); n != 0 || err != nil {
			t.Errorf("purge: %d %v", n, err)
		}
	})

	run("목록", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		add := func(key string, tags map[string]string) {
			r := req(key)
			r.Tags = tags
			create(t, s, r)
		}
		dev, prod := map[string]string{"env": "dev"}, map[string]string{"env": "prod"}
		add("a:1", dev)
		add("a:2", map[string]string{"env": "dev", "team": "x"})
		add("a:3", prod)
		add("a;", dev)
		add("A:1", dev)
		add("b:1", dev)
		other := req("a:9")
		other.ServiceID, other.Tags = "other", dev
		create(t, s, other)
		short := req("a:0")
		short.TTL, short.Tags = time.Second, dev
		create(t, s, short)

		list := func(prefix string, tags map[string]string, after string, limit int) ([]string, bool) {
			t.Helper()
			res, err := s.List(t.Context(), model.ListRequest{
				ServiceID: "svc", Prefix: prefix, Tags: tags, After: after, Limit: limit, Now: Now.Add(2 * time.Second),
			})
			if err != nil {
				t.Fatal(err)
			}
			keys := []string{}
			for _, m := range res.Entries {
				keys = append(keys, m.Key)
			}
			return keys, res.More
		}
		check := func(what string, got []string, expected ...string) {
			t.Helper()
			if !slices.Equal(got, expected) {
				t.Errorf("%s: %v, want %v", what, got, expected)
			}
		}
		keys, more := list("a:", nil, "", 10)
		check("접두어", keys, "a:1", "a:2", "a:3")
		if more {
			t.Error("More")
		}
		keys, _ = list("", dev, "", 10)
		check("태그", keys, "A:1", "a:1", "a:2", "a;", "b:1")
		keys, _ = list("a:", dev, "", 10)
		check("접두어와 태그", keys, "a:1", "a:2")
		keys, _ = list("", map[string]string{"env": "dev", "team": "x"}, "", 10)
		check("태그 모두", keys, "a:2")
		keys, _ = list("", map[string]string{"env": "none"}, "", 10)
		check("없는 태그", keys)

		for name, c := range map[string]struct {
			prefix string
			tags   map[string]string
		}{"접두어": {prefix: "a"}, "태그": {tags: dev}} {
			all, _ := list(c.prefix, c.tags, "", 100)
			var paged []string
			after := ""
			for {
				page, more := list(c.prefix, c.tags, after, 2)
				paged = append(paged, page...)
				if !more {
					break
				}
				after = page[len(page)-1]
			}
			check(name+" 이어 받기", paged, all...)
		}
		res, err := s.List(t.Context(), model.ListRequest{ServiceID: "svc", Prefix: "a:2", Limit: 10, Now: Now})
		if err != nil || len(res.Entries) != 1 || len(res.Entries[0].Tags) != 2 {
			t.Errorf("목록의 태그: %+v %v", res, err)
		}
	})

	run("항목 수 상한", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		capped := func(key string, now time.Time) model.CreateRequest {
			r := req(key)
			r.MaxEntries, r.Now = 2, now
			return r
		}
		create(t, s, capped("a", Now))
		create(t, s, capped("b", Now))
		_, err := s.Create(t.Context(), capped("c", Now))
		want(t, "상한", err, model.ErrMaxEntriesExceeded)
		other := capped("c", Now)
		other.ServiceID = "other"
		create(t, s, other)
		if err := s.Delete(t.Context(), "svc", "a", Now); err != nil {
			t.Fatal(err)
		}
		create(t, s, capped("c", Now))
		later := Now.Add(2 * time.Minute)
		create(t, s, capped("d", later)) // 만료 항목을 지우고 만든다
		create(t, s, capped("e", later))
		_, err = s.Create(t.Context(), capped("f", later))
		want(t, "다시 상한", err, model.ErrMaxEntriesExceeded)
		assertCount(t, s, "svc", 2)

		low := capped("g", later.Add(2*time.Minute))
		low.MaxEntries = 1 // 상한을 낮춘 뒤
		create(t, s, low)
		assertCount(t, s, "svc", 1)
	})

	run("동시에 생성해도 상한을 넘지 않는다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		var ok atomic.Int32
		var wg sync.WaitGroup
		for i := range 50 {
			wg.Go(func() {
				r := req(fmt.Sprint("k", i))
				r.MaxEntries = 10
				_, err := s.Create(t.Context(), r)
				if err == nil {
					ok.Add(1)
				} else {
					want(t, "Create", err, model.ErrMaxEntriesExceeded)
				}
			})
		}
		wg.Wait()
		if ok.Load() != 10 {
			t.Errorf("성공 %d", ok.Load())
		}
		assertCount(t, s, "svc", 10)
	})

	run("purge 는 만료 항목만 limit 건까지 지운다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		for i := range 5 {
			r := req(fmt.Sprint("x", i))
			r.TTL, r.Tags = time.Second, map[string]string{"t": "1"}
			create(t, s, r)
		}
		create(t, s, req("live"))
		forever := req("forever")
		forever.TTL = 0
		create(t, s, forever)
		at := Now.Add(time.Second)
		for _, expected := range []int{3, 2, 0} {
			if n, err := s.PurgeExpired(t.Context(), at, 3); n != expected || err != nil {
				t.Errorf("PurgeExpired: %d %v, want %d", n, err, expected)
			}
		}
		assertCount(t, s, "svc", 2)
		res, err := s.List(t.Context(), model.ListRequest{ServiceID: "svc", Tags: map[string]string{"t": "1"}, Limit: 10, Now: Now})
		if err != nil || len(res.Entries) != 0 {
			t.Errorf("지운 항목의 태그: %+v %v", res, err)
		}
	})

	run("설정에 없는 서비스의 항목을 지운다", func(t *testing.T, s store.EntryStore, _ reopenFn) {
		for _, svc := range []string{"keep", "gone", "gone2"} {
			for _, k := range []string{"a", "b"} {
				r := req(k)
				r.ServiceID, r.TTL = svc, 0
				create(t, s, r)
			}
		}
		for _, expected := range []int{3, 1, 0} {
			if n, err := s.PurgeServices(t.Context(), []string{"keep"}, 3); n != expected || err != nil {
				t.Errorf("PurgeServices: %d %v, want %d", n, err, expected)
			}
		}
		stats, err := s.Stats(t.Context())
		if err != nil || !maps.Equal(stats.Entries, map[string]int{"keep": 2}) {
			t.Errorf("Stats: %v %v", stats.Entries, err)
		}
	})

	run("다시 열어도 데이터와 버전이 남는다", func(t *testing.T, s store.EntryStore, reopen reopenFn) {
		r := req("a")
		r.Tags = map[string]string{"env": "dev"}
		create(t, s, r)
		before, err := s.Update(t.Context(), update("a", 1))
		if err != nil {
			t.Fatal(err)
		}
		s = reopen()
		got, err := s.Get(t.Context(), "svc", "a", Now.Add(time.Second))
		if err != nil || string(got.Value) != "new" {
			t.Fatalf("Get: %q %v", got.Value, err)
		}
		same(t, got.Meta, before)
		assertCount(t, s, "svc", 1)
		if err := s.Ping(t.Context()); err != nil {
			t.Errorf("Ping: %v", err)
		}
	})
}

func assertCount(t *testing.T, s store.EntryStore, serviceID string, expected int) {
	t.Helper()
	stats, err := s.Stats(t.Context())
	if err != nil || stats.Entries[serviceID] != expected {
		t.Errorf("Stats[%s] = %d %v, want %d", serviceID, stats.Entries[serviceID], err, expected)
	}
}
