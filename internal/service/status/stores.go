package status

import (
	"context"
	"errors"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// Entries 는 s 의 실패를 세는 EntryStore 이다. 결과는 바꾸지 않는다.
func (m *Metrics) Entries(s store.EntryStore) store.EntryStore { return entryStore{s, m} }

// Tokens 는 s 의 실패를 세는 TokenStore 이다.
func (m *Metrics) Tokens(s store.TokenStore) store.TokenStore { return tokenStore{s, m} }

type entryStore struct {
	store.EntryStore
	m *Metrics
}

func (s entryStore) count(op string, err error) { s.m.storeError("entry", op, err) }

func (s entryStore) Create(ctx context.Context, req model.CreateRequest) (model.EntryMeta, error) {
	out, err := s.EntryStore.Create(ctx, req)
	s.count("create", err)
	return out, err
}

func (s entryStore) Get(ctx context.Context, serviceID, key string, now time.Time) (model.Entry, error) {
	out, err := s.EntryStore.Get(ctx, serviceID, key, now)
	s.count("get", err)
	return out, err
}

func (s entryStore) GetMeta(ctx context.Context, serviceID, key string, now time.Time) (model.EntryMeta, error) {
	out, err := s.EntryStore.GetMeta(ctx, serviceID, key, now)
	s.count("get_meta", err)
	return out, err
}

func (s entryStore) List(ctx context.Context, req model.ListRequest) (model.ListResult, error) {
	out, err := s.EntryStore.List(ctx, req)
	s.count("list", err)
	return out, err
}

func (s entryStore) Update(ctx context.Context, req model.UpdateRequest) (model.EntryMeta, error) {
	out, err := s.EntryStore.Update(ctx, req)
	s.count("update", err)
	return out, err
}

func (s entryStore) Touch(ctx context.Context, req model.TouchRequest) (model.EntryMeta, error) {
	out, err := s.EntryStore.Touch(ctx, req)
	s.count("touch", err)
	return out, err
}

func (s entryStore) Delete(ctx context.Context, serviceID, key string, now time.Time) error {
	err := s.EntryStore.Delete(ctx, serviceID, key, now)
	s.count("delete", err)
	return err
}

func (s entryStore) PurgeExpired(ctx context.Context, now time.Time, limit int) (int, error) {
	n, err := s.EntryStore.PurgeExpired(ctx, now, limit)
	s.count("purge", err)
	return n, err
}

func (s entryStore) PurgeServices(ctx context.Context, keep []string, limit int) (int, error) {
	n, err := s.EntryStore.PurgeServices(ctx, keep, limit)
	s.count("purge", err)
	return n, err
}

func (s entryStore) Stats(ctx context.Context) (model.EntryStats, error) {
	out, err := s.EntryStore.Stats(ctx)
	s.count("stats", err)
	return out, err
}

func (s entryStore) Ping(ctx context.Context) error {
	err := s.EntryStore.Ping(ctx)
	s.count("ping", err)
	return err
}

type tokenStore struct {
	store.TokenStore
	m *Metrics
}

func (s tokenStore) count(op string, err error) { s.m.storeError("token", op, err) }

func (s tokenStore) Issue(ctx context.Context, req model.IssueRequest) (model.IssueResult, error) {
	out, err := s.TokenStore.Issue(ctx, req)
	s.count("issue", err)
	return out, err
}

func (s tokenStore) Get(ctx context.Context, token string) (model.TokenRecord, error) {
	out, err := s.TokenStore.Get(ctx, token)
	if !errors.Is(err, model.ErrTokenNotFound) { // 모르는 Token 의 요청이다
		s.count("get", err)
	}
	return out, err
}

func (s tokenStore) Revoke(ctx context.Context, token string, now time.Time) error {
	err := s.TokenStore.Revoke(ctx, token, now)
	if !errors.Is(err, model.ErrTokenNotFound) {
		s.count("revoke", err)
	}
	return err
}

func (s tokenStore) RevokeApp(ctx context.Context, kind model.TokenKind, serviceID, appID string, now time.Time) ([]model.TokenRecord, error) {
	out, err := s.TokenStore.RevokeApp(ctx, kind, serviceID, appID, now)
	s.count("revoke_app", err)
	return out, err
}

func (s tokenStore) ListApps(ctx context.Context, serviceID string, includeInactive bool, now time.Time) ([]model.TokenRecord, error) {
	out, err := s.TokenStore.ListApps(ctx, serviceID, includeInactive, now)
	s.count("list_apps", err)
	return out, err
}

func (s tokenStore) PurgeExpired(ctx context.Context, olderThan time.Time, limit int) (int, error) {
	n, err := s.TokenStore.PurgeExpired(ctx, olderThan, limit)
	s.count("purge", err)
	return n, err
}

func (s tokenStore) Ping(ctx context.Context) error {
	err := s.TokenStore.Ping(ctx)
	s.count("ping", err)
	return err
}
