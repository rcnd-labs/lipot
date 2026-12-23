// Package storetest 는 모든 Store 구현체에 똑같이 실행하는 테스트이다.
package storetest

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// Now 는 테스트가 쓰는 기준 시각이다.
var Now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

// OpenEntryStore 는 빈 저장소를 연다. 닫기는 t.Cleanup 으로 등록한다.
type OpenEntryStore func(t *testing.T) store.EntryStore

// EntryStore 는 구현체가 지켜야 하는 동작을 확인한다.
func EntryStore(t *testing.T, open OpenEntryStore) {
	req := model.CreateRequest{
		ServiceID: "svc", Key: "config:a", Value: []byte("v"), TTL: time.Minute,
		MaxEntries: 10, Now: Now,
	}
	t.Run("생성한 항목을 조회한다", func(t *testing.T) {
		s := open(t)
		meta, err := s.Create(t.Context(), req)
		if err != nil || meta.Version != 1 {
			t.Fatalf("Create: version=%d err=%v", meta.Version, err)
		}
		got, err := s.Get(t.Context(), "svc", "config:a", Now)
		if err != nil || !bytes.Equal(got.Value, req.Value) {
			t.Fatalf("Get: %q err=%v", got.Value, err)
		}
		if _, err := s.Get(t.Context(), "other", "config:a", Now); !errors.Is(err, model.ErrEntryNotFound) {
			t.Errorf("다른 서비스의 조회: %v", err)
		}
		if _, err := s.Get(t.Context(), "svc", "config:a", Now.Add(time.Minute)); !errors.Is(err, model.ErrEntryNotFound) {
			t.Errorf("만료시각의 조회: %v", err)
		}
	})
	t.Run("유효한 키는 다시 만들 수 없다", func(t *testing.T) {
		s := open(t)
		if _, err := s.Create(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(t.Context(), req); !errors.Is(err, model.ErrKeyExists) {
			t.Errorf("두 번째 Create: %v", err)
		}
	})
}
