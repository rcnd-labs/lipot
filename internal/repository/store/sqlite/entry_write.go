package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/rcnd-labs/rcnd-go/dbs"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// write 는 run 을 그룹 커밋의 한 요청으로 실행한다. run 은 받은 ctx 로 실행해야 묶음의 트랜잭션에 든다.
func (s *EntryStore) write(ctx context.Context, run func(context.Context) error) error {
	return storeError(s.writer.do(ctx, run))
}

func (s *EntryStore) exec(ctx context.Context, query string, params any) error {
	_, err := dbs.Exec(ctx, s.db.w, query, params)
	return err
}

// find 는 만료 여부와 관계없이 저장된 항목을 읽는다.
func (s *EntryStore) find(ctx context.Context, serviceID, key string) (model.EntryMeta, bool, error) {
	row, err := dbs.SelectOne[metaRow](ctx, s.db.w, findSQL, dbs.P{"service_id": serviceID, "key": key})
	if errors.Is(err, dbs.ErrNotFound) {
		return model.EntryMeta{}, false, nil
	}
	if err != nil {
		return model.EntryMeta{}, false, err
	}
	meta, err := row.model()
	return meta, err == nil, err
}

// findAlive 는 유효한 항목을 읽는다. 없거나 만료됐으면 model.ErrEntryNotFound 이다.
func (s *EntryStore) findAlive(ctx context.Context, serviceID, key string, now time.Time) (model.EntryMeta, error) {
	meta, ok, err := s.find(ctx, serviceID, key)
	if err == nil && (!ok || !isAlive(meta, now)) {
		err = model.ErrEntryNotFound
	}
	return meta, err
}

// remove 는 항목의 값·태그·메타를 지우고 서비스의 항목 수를 줄인다.
func (s *EntryStore) remove(ctx context.Context, serviceID, key string) error {
	p := dbs.P{"service_id": serviceID, "key": key}
	for _, query := range []string{
		"DELETE FROM entry_value WHERE service_id = :service_id AND entry_key = :key",
		"DELETE FROM entry_tag WHERE service_id = :service_id AND entry_key = :key",
		"DELETE FROM entry_meta WHERE service_id = :service_id AND entry_key = :key",
		"UPDATE service_usage SET entry_count = entry_count - 1 WHERE service_id = :service_id",
	} {
		if err := s.exec(ctx, query, p); err != nil {
			return err
		}
	}
	return nil
}

type entryID struct {
	ServiceID string `db:"service_id"`
	Key       string `db:"entry_key"`
}

// removeSelected 는 query 가 고른 항목을 지우고 지운 수를 돌려준다.
func (s *EntryStore) removeSelected(ctx context.Context, query string, params any) (int, error) {
	ids, err := dbs.Select[entryID](ctx, s.db.w, query, params)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := s.remove(ctx, id.ServiceID, id.Key); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func (s *EntryStore) usage(ctx context.Context, serviceID string) (int, error) {
	n, err := dbs.SelectOne[int](ctx, s.db.w,
		"SELECT entry_count FROM service_usage WHERE service_id = :service_id", dbs.P{"service_id": serviceID})
	if errors.Is(err, dbs.ErrNotFound) {
		return 0, nil
	}
	return n, err
}

// makeRoom 은 서비스의 저장 항목 수가 상한이면 만료 항목을 필요한 만큼 지운다.
func (s *EntryStore) makeRoom(ctx context.Context, serviceID string, maxEntries int, now time.Time) error {
	n, err := s.usage(ctx, serviceID)
	if err != nil || n < maxEntries {
		return err
	}
	need := n - maxEntries + 1
	removed, err := s.removeSelected(ctx, `SELECT service_id, entry_key FROM entry_meta INDEXED BY idx_meta_expires
 WHERE expires_at IS NOT NULL AND expires_at <= :now AND service_id = :service_id LIMIT :limit`,
		dbs.P{"now": now.UnixMilli(), "service_id": serviceID, "limit": need})
	if err == nil && removed < need {
		err = model.ErrMaxEntriesExceeded
	}
	return err
}

func (s *EntryStore) setTags(ctx context.Context, serviceID, key string, tags map[string]string) error {
	for k, v := range tags {
		if err := s.exec(ctx, `INSERT INTO entry_tag (service_id, entry_key, tag_key, tag_value)
 VALUES (:service_id, :key, :tag_key, :tag_value)`,
			dbs.P{"service_id": serviceID, "key": key, "tag_key": k, "tag_value": v}); err != nil {
			return err
		}
	}
	return nil
}

// Create 는 새 항목을 버전 1 로 만든다. 만료된 같은 키는 지우고 새로 만든다.
func (s *EntryStore) Create(ctx context.Context, req model.CreateRequest) (model.EntryMeta, error) {
	var out model.EntryMeta
	err := s.write(ctx, func(ctx context.Context) error {
		old, exists, err := s.find(ctx, req.ServiceID, req.Key)
		if err != nil {
			return err
		}
		if exists {
			if isAlive(old, req.Now) {
				return model.ErrKeyExists
			}
			if err := s.remove(ctx, req.ServiceID, req.Key); err != nil {
				return err
			}
		}
		if err := s.makeRoom(ctx, req.ServiceID, req.MaxEntries, req.Now); err != nil {
			return err
		}
		now, ttl := req.Now.UnixMilli(), ttlMillis(req.TTL)
		var expires sql.NullInt64
		if ttl > 0 {
			expires = sql.NullInt64{Int64: now + ttl, Valid: true}
		}
		p := dbs.P{
			"service_id": req.ServiceID, "key": req.Key, "now": now, "expires_at": expires, "ttl_ms": ttl,
			"value_size": len(req.Value), "value_checksum": req.ValueChecksum, "value": blob(req.Value),
			"app": req.CreatedBy.AppID, "instance": req.CreatedBy.InstanceID,
		}
		for _, query := range []string{
			`INSERT INTO entry_meta (service_id, entry_key, version, created_at, updated_at, expires_at, ttl_ms,
 value_size, value_checksum, created_by_app, created_by_instance, updated_by_app, updated_by_instance)
 VALUES (:service_id, :key, 1, :now, :now, :expires_at, :ttl_ms, :value_size, :value_checksum, :app, :instance, :app, :instance)`,
			"INSERT INTO entry_value (service_id, entry_key, value) VALUES (:service_id, :key, :value)",
			`INSERT INTO service_usage (service_id, entry_count) VALUES (:service_id, 1)
 ON CONFLICT (service_id) DO UPDATE SET entry_count = entry_count + 1`,
		} {
			if err := s.exec(ctx, query, p); err != nil {
				return err
			}
		}
		if err := s.setTags(ctx, req.ServiceID, req.Key, req.Tags); err != nil {
			return err
		}
		out, _, err = s.find(ctx, req.ServiceID, req.Key)
		return err
	})
	if err != nil {
		return model.EntryMeta{}, err
	}
	return out, nil
}

// blob 은 빈 값이 NULL 로 저장되지 않게 한다.
func blob(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

// Update 는 저장된 버전이 같을 때만 값(과 태그)을 바꾸고 버전을 1 올린다.
func (s *EntryStore) Update(ctx context.Context, req model.UpdateRequest) (model.EntryMeta, error) {
	var out model.EntryMeta
	err := s.write(ctx, func(ctx context.Context) error {
		old, err := s.findAlive(ctx, req.ServiceID, req.Key, req.Now)
		if err != nil {
			return err
		}
		if old.Version != req.ExpectedVersion {
			return model.ErrVersionConflict
		}
		now := req.Now.UnixMilli()
		ttl := ttlMillis(old.TTL)
		var expires sql.NullInt64
		if !old.ExpiresAt.IsZero() {
			expires = sql.NullInt64{Int64: old.ExpiresAt.UnixMilli(), Valid: true}
		}
		if req.ApplyExpiry {
			if old.TTL == 0 && req.TTL > 0 {
				return model.ErrNoExpiryEntry
			}
			if old.TTL > 0 {
				if req.TTL > 0 {
					ttl = ttlMillis(req.TTL)
				}
				expires = sql.NullInt64{Int64: now + ttl, Valid: true}
			}
		}
		p := dbs.P{
			"service_id": req.ServiceID, "key": req.Key, "now": now, "expires_at": expires, "ttl_ms": ttl,
			"value_size": len(req.Value), "value_checksum": req.ValueChecksum, "value": blob(req.Value),
			"app": req.UpdatedBy.AppID, "instance": req.UpdatedBy.InstanceID,
		}
		queries := []string{
			`UPDATE entry_meta SET version = version + 1, updated_at = :now, expires_at = :expires_at, ttl_ms = :ttl_ms,
 value_size = :value_size, value_checksum = :value_checksum, updated_by_app = :app, updated_by_instance = :instance
 WHERE service_id = :service_id AND entry_key = :key`,
			"UPDATE entry_value SET value = :value WHERE service_id = :service_id AND entry_key = :key",
		}
		if req.Tags != nil {
			queries = append(queries, "DELETE FROM entry_tag WHERE service_id = :service_id AND entry_key = :key")
		}
		for _, query := range queries {
			if err := s.exec(ctx, query, p); err != nil {
				return err
			}
		}
		if req.Tags != nil {
			if err := s.setTags(ctx, req.ServiceID, req.Key, *req.Tags); err != nil {
				return err
			}
		}
		out, _, err = s.find(ctx, req.ServiceID, req.Key)
		return err
	})
	if err != nil {
		return model.EntryMeta{}, err
	}
	return out, nil
}

// Touch 는 만료시각과 TTL 만 바꾼다.
func (s *EntryStore) Touch(ctx context.Context, req model.TouchRequest) (model.EntryMeta, error) {
	var out model.EntryMeta
	err := s.write(ctx, func(ctx context.Context) error {
		old, err := s.findAlive(ctx, req.ServiceID, req.Key, req.Now)
		if err != nil {
			return err
		}
		if old.ExpiresAt.IsZero() {
			return model.ErrNoExpiryEntry
		}
		ttl := ttlMillis(old.TTL)
		if req.TTL > 0 {
			ttl = ttlMillis(req.TTL)
		}
		if err := s.exec(ctx, `UPDATE entry_meta SET expires_at = :expires_at, ttl_ms = :ttl_ms
 WHERE service_id = :service_id AND entry_key = :key`,
			dbs.P{"expires_at": req.Now.UnixMilli() + ttl, "ttl_ms": ttl, "service_id": req.ServiceID, "key": req.Key}); err != nil {
			return err
		}
		out, _, err = s.find(ctx, req.ServiceID, req.Key)
		return err
	})
	if err != nil {
		return model.EntryMeta{}, err
	}
	return out, nil
}

// Delete 는 유효한 항목을 지운다.
func (s *EntryStore) Delete(ctx context.Context, serviceID, key string, now time.Time) error {
	return s.write(ctx, func(ctx context.Context) error {
		if _, err := s.findAlive(ctx, serviceID, key, now); err != nil {
			return err
		}
		return s.remove(ctx, serviceID, key)
	})
}

// PurgeExpired 는 만료 항목을 limit 건까지 지운다.
func (s *EntryStore) PurgeExpired(ctx context.Context, now time.Time, limit int) (int, error) {
	var n int
	err := s.write(ctx, func(ctx context.Context) (err error) {
		n, err = s.removeSelected(ctx, `SELECT service_id, entry_key FROM entry_meta
 WHERE expires_at IS NOT NULL AND expires_at <= :now ORDER BY expires_at LIMIT :limit`,
			dbs.P{"now": now.UnixMilli(), "limit": limit})
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// PurgeServices 는 keepServiceIDs 에 없는 서비스의 항목을 limit 건까지 지운다. 무제한 항목도 지운다.
func (s *EntryStore) PurgeServices(ctx context.Context, keepServiceIDs []string, limit int) (int, error) {
	var n int
	err := s.write(ctx, func(ctx context.Context) error {
		n = 0
		rows, err := dbs.Select[usageRow](ctx, s.db.w, usageSQL, nil)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if n >= limit {
				break
			}
			if slices.Contains(keepServiceIDs, r.ServiceID) {
				continue
			}
			removed, err := s.removeSelected(ctx,
				"SELECT service_id, entry_key FROM entry_meta WHERE service_id = :service_id LIMIT :limit",
				dbs.P{"service_id": r.ServiceID, "limit": limit - n})
			if err != nil {
				return err
			}
			n += removed
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
