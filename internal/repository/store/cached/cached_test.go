package cached

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
	"github.com/rcnd-labs/lipot/internal/repository/store/sqlite"
	"github.com/rcnd-labs/lipot/internal/repository/store/storetest"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	inner, err := sqlite.OpenEntry(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(inner, time.Hour, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 캐시를 켜도 저장 인터페이스의 동작은 같아야 한다.
func TestEntryStore(t *testing.T) {
	storetest.EntryStore(t, func(t *testing.T) (store.EntryStore, func() store.EntryStore) {
		path := filepath.Join(t.TempDir(), "entries.db")
		s := open(t, path)
		return s, func() store.EntryStore {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open(t, path)
			return s
		}
	})
}

func create(t *testing.T, s *Store, key string, ttl time.Duration) {
	t.Helper()
	if _, err := s.Create(context.Background(), model.CreateRequest{
		ServiceID: "svc", Key: key, Value: []byte("1"), TTL: ttl, MaxEntries: 100, Now: storetest.Now,
	}); err != nil {
		t.Fatal(err)
	}
}

func get(s *Store, key string, now time.Time) (model.Entry, error) {
	return s.Get(context.Background(), "svc", key, now)
}

func TestHitAndInvalidate(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "e.db"))
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	create(t, s, "a", time.Hour)

	for range 2 {
		if _, err := get(s, "a", storetest.Now); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.CacheStats(); st.Hits != 1 || st.Items != 1 {
		t.Fatalf("두 번째 조회는 적중이어야 한다: %+v", st)
	}

	if _, err := s.Update(ctx, model.UpdateRequest{ServiceID: "svc", Key: "a", Value: []byte("2"), ExpectedVersion: 1, Now: storetest.Now}); err != nil {
		t.Fatal(err)
	}
	if e, err := get(s, "a", storetest.Now); err != nil || string(e.Value) != "2" || e.Meta.Version != 2 {
		t.Fatalf("갱신 뒤의 조회: %q v%d %v", e.Value, e.Meta.Version, err)
	}

	if err := s.Delete(ctx, "svc", "a", storetest.Now); err != nil {
		t.Fatal(err)
	}
	if _, err := get(s, "a", storetest.Now); model.CodeOf(err) != model.CodeEntryNotFound {
		t.Fatalf("삭제 뒤의 조회: %v", err)
	}
}

// 캐시에 있어도 요청 시각에 만료됐으면 돌려주지 않는다.
func TestExpiredEntryIsNotServed(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "e.db"))
	defer func() { _ = s.Close() }()
	create(t, s, "a", time.Minute)
	if _, err := get(s, "a", storetest.Now); err != nil {
		t.Fatal(err)
	}
	if _, err := get(s, "a", storetest.Now.Add(time.Minute)); model.CodeOf(err) != model.CodeEntryNotFound {
		t.Fatalf("만료 시각의 조회: %v", err)
	}
}

func TestPurgeServicesClearsAll(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "e.db"))
	defer func() { _ = s.Close() }()
	create(t, s, "a", time.Hour)
	if _, err := get(s, "a", storetest.Now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PurgeServices(context.Background(), []string{"other"}, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := get(s, "a", storetest.Now); model.CodeOf(err) != model.CodeEntryNotFound {
		t.Fatalf("서비스 정리 뒤의 조회: %v", err)
	}
}

// 갱신과 조회가 겹쳐도, 갱신이 반환한 뒤에는 그보다 오래된 버전이 조회되지 않는다.
func TestNoStaleValueAfterUpdate(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "e.db"))
	defer func() { _ = s.Close() }()
	const keys, updates = 4, 100
	var wg sync.WaitGroup
	for i := range keys {
		key := "k" + strconv.Itoa(i)
		create(t, s, key, time.Hour)
		done := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					if _, err := get(s, key, storetest.Now); err != nil {
						t.Error(err)
						return
					}
				}
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer close(done)
			for v := int64(1); v <= updates; v++ {
				if _, err := s.Update(context.Background(), model.UpdateRequest{
					ServiceID: "svc", Key: key, Value: []byte("x"), ExpectedVersion: v, Now: storetest.Now,
				}); err != nil {
					t.Error(err)
					return
				}
				if e, err := get(s, key, storetest.Now); err != nil || e.Meta.Version < v+1 {
					t.Errorf("%s: 갱신 %d 뒤에 버전 %d 가 조회됐다 (%v)", key, v+1, e.Meta.Version, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
