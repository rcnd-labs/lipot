package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// metaColumns 는 scanMeta 가 읽는 순서의 열이다. 태그는 JSON 객체 하나로 함께 읽는다.
const metaColumns = `m.service_id, m.entry_key, m.version, m.created_at, m.updated_at, m.expires_at, m.ttl_ms,
 m.value_size, m.value_checksum, m.created_by_app, m.created_by_instance, m.updated_by_app, m.updated_by_instance,
 (SELECT json_group_object(g.tag_key, g.tag_value) FROM entry_tag g
   WHERE g.service_id = m.service_id AND g.entry_key = m.entry_key)`

const alive = `(m.expires_at IS NULL OR m.expires_at > ?)`

const (
	getMetaSQL = `SELECT ` + metaColumns + ` FROM entry_meta m
 WHERE m.service_id = ? AND m.entry_key = ? AND ` + alive
	getSQL = `SELECT ` + metaColumns + `, v.value FROM entry_meta m
 JOIN entry_value v ON v.service_id = m.service_id AND v.entry_key = m.entry_key
 WHERE m.service_id = ? AND m.entry_key = ? AND ` + alive
	findSQL = `SELECT ` + metaColumns + ` FROM entry_meta m WHERE m.service_id = ? AND m.entry_key = ?`
)

// EntryStore 는 SQLite 파일 하나를 쓰는 store.EntryStore 이다.
type EntryStore struct {
	db           pools
	writer       *writer
	get, getMeta *sql.Stmt
}

var _ store.EntryStore = (*EntryStore)(nil)

// OpenEntry 는 항목 DB 파일을 열고 스키마를 최신으로 맞춘다.
func OpenEntry(ctx context.Context, path string) (*EntryStore, error) {
	db, err := openPools(ctx, path, migrationFiles)
	if err != nil {
		return nil, err
	}
	s := &EntryStore{db: db}
	if s.get, err = db.r.PrepareContext(ctx, getSQL); err == nil {
		s.getMeta, err = db.r.PrepareContext(ctx, getMetaSQL)
	}
	if err != nil {
		_ = db.close()
		return nil, storeError(err)
	}
	s.writer = newWriter(db.w)
	return s, nil
}

// Close 는 대기 중인 쓰기를 처리한 뒤 닫는다.
func (s *EntryStore) Close() error {
	s.writer.close()
	return s.db.close()
}

// Ping 은 DB 를 읽을 수 있는지 확인한다.
func (s *EntryStore) Ping(ctx context.Context) error {
	var n int
	return storeError(s.db.r.QueryRowContext(ctx, "SELECT count(*) FROM service_usage").Scan(&n))
}

type scanner interface{ Scan(dest ...any) error }

func scanMeta(row scanner, extra ...any) (model.EntryMeta, error) {
	var (
		m                     model.EntryMeta
		created, updated, ttl int64
		expires               sql.NullInt64
		tags                  string
	)
	dest := append([]any{&m.ServiceID, &m.Key, &m.Version, &created, &updated, &expires, &ttl,
		&m.ValueSize, &m.ValueChecksum, &m.CreatedBy.AppID, &m.CreatedBy.InstanceID,
		&m.UpdatedBy.AppID, &m.UpdatedBy.InstanceID, &tags}, extra...)
	if err := row.Scan(dest...); err != nil {
		return model.EntryMeta{}, err
	}
	m.CreatedAt, m.UpdatedAt, m.TTL = fromMillis(created), fromMillis(updated), time.Duration(ttl)*time.Millisecond
	if expires.Valid {
		m.ExpiresAt = fromMillis(expires.Int64)
	}
	if tags != "{}" {
		if err := json.Unmarshal([]byte(tags), &m.Tags); err != nil {
			return model.EntryMeta{}, err
		}
	}
	return m, nil
}

func fromMillis(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

// ttlMillis 는 0(무제한)이 아닌 TTL 이 0 으로 잘리지 않게 한다.
func ttlMillis(ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	return max(ttl.Milliseconds(), 1)
}

func isAlive(m model.EntryMeta, now time.Time) bool {
	return m.ExpiresAt.IsZero() || m.ExpiresAt.UnixMilli() > now.UnixMilli()
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return model.ErrEntryNotFound
	}
	return storeError(err)
}

// Get 은 유효한 항목의 정보와 값을 돌려준다.
func (s *EntryStore) Get(ctx context.Context, serviceID, key string, now time.Time) (model.Entry, error) {
	var value []byte
	meta, err := scanMeta(s.get.QueryRowContext(ctx, serviceID, key, now.UnixMilli()), &value)
	if err != nil {
		return model.Entry{}, notFound(err)
	}
	return model.Entry{Meta: meta, Value: value}, nil
}

// GetMeta 는 값을 읽지 않고 정보만 돌려준다.
func (s *EntryStore) GetMeta(ctx context.Context, serviceID, key string, now time.Time) (model.EntryMeta, error) {
	meta, err := scanMeta(s.getMeta.QueryRowContext(ctx, serviceID, key, now.UnixMilli()))
	if err != nil {
		return model.EntryMeta{}, notFound(err)
	}
	return meta, nil
}

// keyRange 는 접두어와 After 를 키의 범위 조건으로 만든다.
// 하한은 하나만 둔다. 둘이면 SQLite 가 하나만 탐색 시작점으로 써서 앞의 키를 모두 읽을 수 있다.
func keyRange(column, prefix, after string) (string, []any) {
	cond, args := column+" > ?", []any{after}
	if prefix == "" {
		return cond, args
	}
	if prefix > after {
		cond, args = column+" >= ?", []any{prefix}
	}
	// 0x7F 는 키에 쓸 수 있는 어떤 문자보다 크다.
	return cond + " AND " + column + " < ?", append(args, prefix+"\x7f")
}

// probeLimit 은 태그마다 건수를 셀 때의 상한이다. 그보다 많으면 어느 태그로 읽든 차이가 크지 않다고 본다.
const probeLimit = 1000

// driverTag 는 태그 가운데 해당 항목이 가장 적은 것을 고른다. 태그가 하나면 세지 않는다.
func (s *EntryStore) driverTag(ctx context.Context, req model.ListRequest) (string, error) {
	keys := slices.Sorted(maps.Keys(req.Tags))
	if len(keys) < 2 {
		return strings.Join(keys, ""), nil
	}
	best, bestCount := keys[0], probeLimit+1
	cond, bounds := keyRange("entry_key", req.Prefix, req.After)
	query := `SELECT count(*) FROM (SELECT 1 FROM entry_tag INDEXED BY idx_tag_lookup
 WHERE service_id = ? AND tag_key = ? AND tag_value = ? AND ` + cond + ` LIMIT ?)`
	for _, k := range keys {
		args := append([]any{req.ServiceID, k, req.Tags[k]}, bounds...)
		var n int
		if err := s.db.r.QueryRowContext(ctx, query, append(args, probeLimit)...).Scan(&n); err != nil {
			return "", err
		}
		if n < bestCount {
			best, bestCount = k, n
		}
	}
	return best, nil
}

// listQuery 는 목록 쿼리를 만든다. 태그가 있으면 driver 태그의 인덱스를 키 순서로 읽고 나머지를 확인한다.
func listQuery(req model.ListRequest, driver string) (string, []any) {
	var (
		where []string
		args  []any
		from  = "entry_meta m"
		key   = "m.entry_key"
	)
	add := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}
	if len(req.Tags) > 0 {
		from = `entry_tag t INDEXED BY idx_tag_lookup
 CROSS JOIN entry_meta m ON m.service_id = t.service_id AND m.entry_key = t.entry_key`
		key = "t.entry_key"
		add("t.service_id = ? AND t.tag_key = ? AND t.tag_value = ?", req.ServiceID, driver, req.Tags[driver])
	} else {
		add("m.service_id = ?", req.ServiceID)
	}
	cond, bounds := keyRange(key, req.Prefix, req.After)
	add(cond, bounds...)
	add(alive, req.Now.UnixMilli())
	for _, k := range slices.Sorted(maps.Keys(req.Tags)) {
		if k != driver {
			add(`EXISTS (SELECT 1 FROM entry_tag x WHERE x.service_id = m.service_id AND x.entry_key = m.entry_key
 AND x.tag_key = ? AND x.tag_value = ?)`, k, req.Tags[k])
		}
	}
	query := "SELECT " + metaColumns + " FROM " + from + " WHERE " + strings.Join(where, " AND ") +
		" ORDER BY " + key + " LIMIT ?"
	return query, append(args, req.Limit+1) // 한 건 더 읽어 뒤가 있는지 확인한다.
}

// List 는 접두어와 태그를 모두 만족하는 유효한 항목을 키 순서로 돌려준다.
func (s *EntryStore) List(ctx context.Context, req model.ListRequest) (model.ListResult, error) {
	if req.Limit <= 0 {
		return model.ListResult{}, model.NewError(model.CodeBadRequest, "limit must be positive")
	}
	driver, err := s.driverTag(ctx, req)
	if err != nil {
		return model.ListResult{}, storeError(err)
	}
	query, args := listQuery(req, driver)
	rows, err := s.db.r.QueryContext(ctx, query, args...)
	if err != nil {
		return model.ListResult{}, storeError(err)
	}
	defer func() { _ = rows.Close() }()
	var out model.ListResult
	for rows.Next() {
		meta, err := scanMeta(rows)
		if err != nil {
			return model.ListResult{}, storeError(err)
		}
		if len(out.Entries) == req.Limit {
			out.More = true
			break
		}
		out.Entries = append(out.Entries, meta)
	}
	if err := rows.Err(); err != nil {
		return model.ListResult{}, storeError(err)
	}
	return out, nil
}

// Stats 는 서비스별 저장 항목 수를 돌려준다.
func (s *EntryStore) Stats(ctx context.Context) (model.EntryStats, error) {
	out := model.EntryStats{Entries: map[string]int{}}
	rows, err := s.db.r.QueryContext(ctx, "SELECT service_id, entry_count FROM service_usage WHERE entry_count > 0")
	if err != nil {
		return out, storeError(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return out, storeError(err)
		}
		out.Entries[id] = n
	}
	return out, storeError(rows.Err())
}
