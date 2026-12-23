package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// write 는 run 을 그룹 커밋의 한 요청으로 실행한다.
func (s *EntryStore) write(ctx context.Context, run func(*sql.Tx) error) error {
	return storeError(s.writer.do(ctx, run))
}

// find 는 만료 여부와 관계없이 저장된 항목을 읽는다.
func find(tx *sql.Tx, serviceID, key string) (model.EntryMeta, bool, error) {
	meta, err := scanMeta(tx.QueryRow(findSQL, serviceID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return model.EntryMeta{}, false, nil
	}
	return meta, err == nil, err
}

// findAlive 는 유효한 항목을 읽는다. 없거나 만료됐으면 model.ErrEntryNotFound 이다.
func findAlive(tx *sql.Tx, serviceID, key string, now time.Time) (model.EntryMeta, error) {
	meta, ok, err := find(tx, serviceID, key)
	if err == nil && (!ok || !isAlive(meta, now)) {
		err = model.ErrEntryNotFound
	}
	return meta, err
}

// remove 는 항목의 값·태그·메타를 지우고 서비스의 항목 수를 줄인다.
func remove(tx *sql.Tx, serviceID, key string) error {
	for _, query := range []string{
		"DELETE FROM entry_value WHERE service_id = ? AND entry_key = ?",
		"DELETE FROM entry_tag WHERE service_id = ? AND entry_key = ?",
		"DELETE FROM entry_meta WHERE service_id = ? AND entry_key = ?",
	} {
		if _, err := tx.Exec(query, serviceID, key); err != nil {
			return err
		}
	}
	_, err := tx.Exec("UPDATE service_usage SET entry_count = entry_count - 1 WHERE service_id = ?", serviceID)
	return err
}

type entryID struct{ serviceID, key string }

// removeSelected 는 query 가 고른 (service_id, entry_key) 의 항목을 지우고 지운 수를 돌려준다.
func removeSelected(tx *sql.Tx, query string, args ...any) (int, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return 0, err
	}
	var ids []entryID
	for rows.Next() {
		var id entryID
		if err := rows.Scan(&id.serviceID, &id.key); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := remove(tx, id.serviceID, id.key); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func usage(tx *sql.Tx, serviceID string) (int, error) {
	var n int
	err := tx.QueryRow("SELECT entry_count FROM service_usage WHERE service_id = ?", serviceID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// makeRoom 은 서비스의 저장 항목 수가 상한이면 만료 항목을 필요한 만큼 지운다.
func makeRoom(tx *sql.Tx, serviceID string, maxEntries int, now time.Time) error {
	n, err := usage(tx, serviceID)
	if err != nil || n < maxEntries {
		return err
	}
	need := n - maxEntries + 1
	removed, err := removeSelected(tx, `SELECT service_id, entry_key FROM entry_meta INDEXED BY idx_meta_expires
 WHERE expires_at IS NOT NULL AND expires_at <= ? AND service_id = ? LIMIT ?`, now.UnixMilli(), serviceID, need)
	if err == nil && removed < need {
		err = model.ErrMaxEntriesExceeded
	}
	return err
}

func setTags(tx *sql.Tx, serviceID, key string, tags map[string]string) error {
	for k, v := range tags {
		if _, err := tx.Exec("INSERT INTO entry_tag (service_id, entry_key, tag_key, tag_value) VALUES (?, ?, ?, ?)",
			serviceID, key, k, v); err != nil {
			return err
		}
	}
	return nil
}

// Create 는 새 항목을 버전 1 로 만든다. 만료된 같은 키는 지우고 새로 만든다.
func (s *EntryStore) Create(ctx context.Context, req model.CreateRequest) (model.EntryMeta, error) {
	var out model.EntryMeta
	err := s.write(ctx, func(tx *sql.Tx) error {
		old, exists, err := find(tx, req.ServiceID, req.Key)
		if err != nil {
			return err
		}
		if exists {
			if isAlive(old, req.Now) {
				return model.ErrKeyExists
			}
			if err := remove(tx, req.ServiceID, req.Key); err != nil {
				return err
			}
		}
		if err := makeRoom(tx, req.ServiceID, req.MaxEntries, req.Now); err != nil {
			return err
		}
		now, ttl := req.Now.UnixMilli(), ttlMillis(req.TTL)
		var expires sql.NullInt64
		if ttl > 0 {
			expires = sql.NullInt64{Int64: now + ttl, Valid: true}
		}
		if _, err := tx.Exec(`INSERT INTO entry_meta (service_id, entry_key, version, created_at, updated_at,
 expires_at, ttl_ms, value_size, value_checksum, created_by_app, created_by_instance, updated_by_app, updated_by_instance)
 VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			req.ServiceID, req.Key, now, now, expires, ttl, len(req.Value), req.ValueChecksum,
			req.CreatedBy.AppID, req.CreatedBy.InstanceID, req.CreatedBy.AppID, req.CreatedBy.InstanceID); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO entry_value (service_id, entry_key, value) VALUES (?, ?, ?)",
			req.ServiceID, req.Key, blob(req.Value)); err != nil {
			return err
		}
		if err := setTags(tx, req.ServiceID, req.Key, req.Tags); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO service_usage (service_id, entry_count) VALUES (?, 1)
 ON CONFLICT (service_id) DO UPDATE SET entry_count = entry_count + 1`, req.ServiceID); err != nil {
			return err
		}
		out, _, err = find(tx, req.ServiceID, req.Key)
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
	err := s.write(ctx, func(tx *sql.Tx) error {
		old, err := findAlive(tx, req.ServiceID, req.Key, req.Now)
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
		if _, err := tx.Exec(`UPDATE entry_meta SET version = version + 1, updated_at = ?, expires_at = ?, ttl_ms = ?,
 value_size = ?, value_checksum = ?, updated_by_app = ?, updated_by_instance = ?
 WHERE service_id = ? AND entry_key = ?`,
			now, expires, ttl, len(req.Value), req.ValueChecksum, req.UpdatedBy.AppID, req.UpdatedBy.InstanceID,
			req.ServiceID, req.Key); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE entry_value SET value = ? WHERE service_id = ? AND entry_key = ?",
			blob(req.Value), req.ServiceID, req.Key); err != nil {
			return err
		}
		if req.Tags != nil {
			if _, err := tx.Exec("DELETE FROM entry_tag WHERE service_id = ? AND entry_key = ?",
				req.ServiceID, req.Key); err != nil {
				return err
			}
			if err := setTags(tx, req.ServiceID, req.Key, *req.Tags); err != nil {
				return err
			}
		}
		out, _, err = find(tx, req.ServiceID, req.Key)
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
	err := s.write(ctx, func(tx *sql.Tx) error {
		old, err := findAlive(tx, req.ServiceID, req.Key, req.Now)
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
		if _, err := tx.Exec("UPDATE entry_meta SET expires_at = ?, ttl_ms = ? WHERE service_id = ? AND entry_key = ?",
			req.Now.UnixMilli()+ttl, ttl, req.ServiceID, req.Key); err != nil {
			return err
		}
		out, _, err = find(tx, req.ServiceID, req.Key)
		return err
	})
	if err != nil {
		return model.EntryMeta{}, err
	}
	return out, nil
}

// Delete 는 유효한 항목을 지운다.
func (s *EntryStore) Delete(ctx context.Context, serviceID, key string, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := findAlive(tx, serviceID, key, now); err != nil {
			return err
		}
		return remove(tx, serviceID, key)
	})
}

// PurgeExpired 는 만료 항목을 limit 건까지 지운다.
func (s *EntryStore) PurgeExpired(ctx context.Context, now time.Time, limit int) (int, error) {
	var n int
	err := s.write(ctx, func(tx *sql.Tx) (err error) {
		n, err = removeSelected(tx, `SELECT service_id, entry_key FROM entry_meta
 WHERE expires_at IS NOT NULL AND expires_at <= ? ORDER BY expires_at LIMIT ?`, now.UnixMilli(), limit)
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
	err := s.write(ctx, func(tx *sql.Tx) error {
		n = 0
		rows, err := tx.Query("SELECT service_id FROM service_usage WHERE entry_count > 0 ORDER BY service_id")
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			if !slices.Contains(keepServiceIDs, id) {
				gone = append(gone, id)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range gone {
			if n >= limit {
				break
			}
			removed, err := removeSelected(tx,
				"SELECT service_id, entry_key FROM entry_meta WHERE service_id = ? LIMIT ?", id, limit-n)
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
