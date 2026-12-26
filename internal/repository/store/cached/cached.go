// Package cached 는 EntryStore 의 키 단건 조회를 메모리에 담는 계층이다.
//
// 담는 것은 Get 의 성공한 결과뿐이다. 메타 조회, 목록, 없는 키는 담지 않는다.
// 모든 쓰기가 이 계층을 지나는 것을 전제로 하며, 쓰기가 반환한 뒤 그 키를 비운다.
package cached

import (
	"context"
	"time"

	"github.com/rcnd-labs/rcnd-go/dss"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// 항목 하나에 값과 문자열 외에 드는 크기의 어림값(바이트)
const (
	metaCost = 200
	tagCost  = 48
)

// Store 는 조회 캐시를 더한 EntryStore 이다. 돌려주는 Value 와 Tags 는 공유하므로 바꾸지 않는다.
type Store struct {
	store.EntryStore
	cache *dss.CacheStore[model.Entry]
	ttl   time.Duration
}

// New 는 inner 를 감싼다. ttl 은 캐시에 두는 최대 시간, maxBytes 는 캐시 전체의 크기 상한이다.
func New(inner store.EntryStore, ttl time.Duration, maxBytes int64) (*Store, error) {
	cache, err := dss.NewCacheStore(dss.CacheStoreConfig[model.Entry]{MaxBytes: maxBytes, SizeOf: size})
	if err != nil {
		return nil, err
	}
	return &Store{EntryStore: inner, cache: cache, ttl: ttl}, nil
}

func size(e model.Entry) int64 {
	m := e.Meta
	n := metaCost + len(e.Value) + len(m.ServiceID) + len(m.Key) +
		len(m.CreatedBy.AppID) + len(m.CreatedBy.InstanceID) + len(m.UpdatedBy.AppID) + len(m.UpdatedBy.InstanceID)
	for k, v := range m.Tags {
		n += tagCost + len(k) + len(v)
	}
	return int64(n)
}

// 서비스 ID 와 키에는 NUL 을 쓸 수 없어 구분자로 쓴다.
func cacheKey(serviceID, key string) string { return serviceID + "\x00" + key }

func (s *Store) Get(ctx context.Context, serviceID, key string, now time.Time) (model.Entry, error) {
	k := cacheKey(serviceID, key)
	if e, ok := s.cache.Get(k); ok && (e.Meta.ExpiresAt.IsZero() || e.Meta.ExpiresAt.After(now)) {
		return e, nil
	}
	// 읽기 전에 표를 받는다. 읽는 사이에 쓰기가 끝나면 읽은 값을 담지 않는다.
	token := s.cache.Begin(k)
	e, err := s.EntryStore.Get(ctx, serviceID, key, now)
	if err != nil {
		return model.Entry{}, err
	}
	ttl := s.ttl
	if !e.Meta.ExpiresAt.IsZero() {
		ttl = min(ttl, e.Meta.ExpiresAt.Sub(now))
	}
	if ttl > 0 {
		s.cache.PutIfCurrent(token, e, ttl)
	}
	return e, nil
}

// 아래의 쓰기는 성공과 실패를 가리지 않고 반환한 뒤에 비운다.

func (s *Store) Create(ctx context.Context, req model.CreateRequest) (model.EntryMeta, error) {
	defer s.cache.Clear(cacheKey(req.ServiceID, req.Key))
	return s.EntryStore.Create(ctx, req)
}

func (s *Store) Update(ctx context.Context, req model.UpdateRequest) (model.EntryMeta, error) {
	defer s.cache.Clear(cacheKey(req.ServiceID, req.Key))
	return s.EntryStore.Update(ctx, req)
}

func (s *Store) Touch(ctx context.Context, req model.TouchRequest) (model.EntryMeta, error) {
	defer s.cache.Clear(cacheKey(req.ServiceID, req.Key))
	return s.EntryStore.Touch(ctx, req)
}

func (s *Store) Delete(ctx context.Context, serviceID, key string, now time.Time) error {
	defer s.cache.Clear(cacheKey(serviceID, key))
	return s.EntryStore.Delete(ctx, serviceID, key, now)
}

// PurgeServices 는 지운 키를 알 수 없으므로 전체를 비운다.
// PurgeExpired 는 비우지 않는다. 캐시에 두는 시간이 항목의 남은 수명을 넘지 않는다.
func (s *Store) PurgeServices(ctx context.Context, keepServiceIDs []string, limit int) (int, error) {
	defer s.cache.ClearAll()
	return s.EntryStore.PurgeServices(ctx, keepServiceIDs, limit)
}

// CacheStats 는 캐시의 지표이다.
func (s *Store) CacheStats() model.CacheStats {
	st := s.cache.Stats()
	return model.CacheStats{Hits: st.Hits, Misses: st.Misses, Evictions: st.Evictions, Bytes: st.Bytes, Items: st.Items}
}
