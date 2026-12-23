// Package store 는 저장 인터페이스이다. 동작 규칙은 구현체가 모두 같아야 하며 storetest 가 확인한다.
//
// 시각은 인자로 받는다. 만료시각이 now 보다 뒤이거나 없는 것만 유효하다.
// 쓰기가 성공으로 돌아오면 저장이 끝난 것이다.
package store

import (
	"context"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// EntryStore 는 항목 저장소이다.
type EntryStore interface {
	// Create 는 새 항목을 버전 1 로 만든다. 같은 키의 유효한 항목이 있으면 model.ErrKeyExists,
	// 서비스의 유효 항목이 상한이면 model.ErrMaxEntriesExceeded 이다. 만료된 키는 새로 만든다.
	Create(ctx context.Context, req model.CreateRequest) (model.EntryMeta, error)
	// Get 과 GetMeta 는 없거나 만료됐으면 model.ErrEntryNotFound 이다.
	Get(ctx context.Context, serviceID, key string, now time.Time) (model.Entry, error)
	GetMeta(ctx context.Context, serviceID, key string, now time.Time) (model.EntryMeta, error)
	// List 는 접두어와 태그를 모두 만족하는 유효한 항목을 키 순서로 돌려준다.
	List(ctx context.Context, req model.ListRequest) (model.ListResult, error)
	// Update 는 저장된 버전이 같을 때만 바꾸고 버전을 1 올린다. 다르면 model.ErrVersionConflict 이다.
	// 무제한 항목에 TTL 을 주면 model.ErrNoExpiryEntry 이다.
	Update(ctx context.Context, req model.UpdateRequest) (model.EntryMeta, error)
	// Touch 는 만료시각과 TTL 만 바꾼다. 무제한 항목이면 model.ErrNoExpiryEntry 이다.
	Touch(ctx context.Context, req model.TouchRequest) (model.EntryMeta, error)
	Delete(ctx context.Context, serviceID, key string, now time.Time) error
	// PurgeExpired 와 PurgeServices 는 한 번에 limit 건까지 지우고 지운 수를 돌려준다.
	PurgeExpired(ctx context.Context, now time.Time, limit int) (int, error)
	PurgeServices(ctx context.Context, keepServiceIDs []string, limit int) (int, error)
	Stats(ctx context.Context) (model.EntryStats, error)
	Ping(ctx context.Context) error
	Close() error
}

// TokenStore 는 Token 저장소이다.
// Get 과 Revoke 는 없는 Token 이면 model.ErrTokenNotFound 이다. Get 은 상태와 만료에 상관없이 돌려준다.
// ListApps 는 service Token 을 App ID 순으로, includeInactive 가 아니면 유효한 것만 돌려준다.
// LoadActive 는 원래 만료시각 전의 active·replaced 를, PurgeExpired 는 원래 만료시각이 olderThan 이전인 것을 다룬다.
type TokenStore interface {
	// Issue 는 기존 Token 의 교체·폐기와 max_apps 확인을 발급과 한 번에 처리한다.
	Issue(ctx context.Context, req model.IssueRequest) (model.IssueResult, error)
	Get(ctx context.Context, token string) (model.TokenRecord, error)
	Revoke(ctx context.Context, token string, now time.Time) error
	// RevokeApp 은 App ID 의 아직 쓸 수 있는 Token(교체 유예 중인 것 포함)을 모두 폐기하고 돌려준다.
	// 없으면 model.ErrAppNotFound 이다.
	RevokeApp(ctx context.Context, kind model.TokenKind, serviceID, appID string, now time.Time) ([]model.TokenRecord, error)
	ListApps(ctx context.Context, serviceID string, includeInactive bool, now time.Time) ([]model.TokenRecord, error)
	LoadActive(ctx context.Context, now time.Time) ([]model.TokenRecord, error)
	PurgeExpired(ctx context.Context, olderThan time.Time, limit int) (int, error)
	Ping(ctx context.Context) error
	Close() error
}
