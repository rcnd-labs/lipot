package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/dbs"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// metaColumns 는 metaRow 로 읽는 열이다. 태그는 JSON 객체 하나로 함께 읽는다.
const metaColumns = `m.service_id, m.entry_key, m.version, m.created_at, m.updated_at, m.expires_at, m.ttl_ms,
 m.value_size, m.value_checksum, m.created_by_app, m.created_by_instance, m.updated_by_app, m.updated_by_instance,
 (SELECT json_group_object(g.tag_key, g.tag_value) FROM entry_tag g
   WHERE g.service_id = m.service_id AND g.entry_key = m.entry_key) AS tags`

const alive = `(m.expires_at IS NULL OR m.expires_at > :now)`

const (
	getMetaSQL = `/* entry.getMeta */ SELECT ` + metaColumns + ` FROM entry_meta m
 WHERE m.service_id = :service_id AND m.entry_key = :key AND ` + alive
	getSQL = `/* entry.get */ SELECT ` + metaColumns + `, v.value FROM entry_meta m
 JOIN entry_value v ON v.service_id = m.service_id AND v.entry_key = m.entry_key
 WHERE m.service_id = :service_id AND m.entry_key = :key AND ` + alive
	findSQL = `/* entry.find */ SELECT ` + metaColumns + ` FROM entry_meta m
 WHERE m.service_id = :service_id AND m.entry_key = :key`
)

type metaRow struct {
	ServiceID         string        `db:"service_id"`
	Key               string        `db:"entry_key"`
	Version           int64         `db:"version"`
	CreatedAt         int64         `db:"created_at"`
	UpdatedAt         int64         `db:"updated_at"`
	ExpiresAt         sql.NullInt64 `db:"expires_at"`
	TTL               int64         `db:"ttl_ms"`
	ValueSize         int           `db:"value_size"`
	ValueChecksum     uint32        `db:"value_checksum"`
	CreatedByApp      string        `db:"created_by_app"`
	CreatedByInstance string        `db:"created_by_instance"`
	UpdatedByApp      string        `db:"updated_by_app"`
	UpdatedByInstance string        `db:"updated_by_instance"`
	Tags              string        `db:"tags"`
}

type entryRow struct {
	metaRow
	Value []byte `db:"value"`
}

func (r metaRow) model() (model.EntryMeta, error) {
	m := model.EntryMeta{
		ServiceID: r.ServiceID, Key: r.Key, Version: r.Version,
		CreatedAt: fromMillis(r.CreatedAt), UpdatedAt: fromMillis(r.UpdatedAt),
		TTL: time.Duration(r.TTL) * time.Millisecond, ValueSize: r.ValueSize, ValueChecksum: r.ValueChecksum,
		CreatedBy: model.Actor{AppID: r.CreatedByApp, InstanceID: r.CreatedByInstance},
		UpdatedBy: model.Actor{AppID: r.UpdatedByApp, InstanceID: r.UpdatedByInstance},
	}
	if r.ExpiresAt.Valid {
		m.ExpiresAt = fromMillis(r.ExpiresAt.Int64)
	}
	if r.Tags != "{}" {
		if err := json.Unmarshal([]byte(r.Tags), &m.Tags); err != nil {
			return model.EntryMeta{}, err
		}
	}
	return m, nil
}

// EntryStore 는 SQLite 파일 하나를 쓰는 store.EntryStore 이다.
type EntryStore struct {
	db     pools
	writer *writer
}

var _ store.EntryStore = (*EntryStore)(nil)

// OpenEntry 는 항목 DB 파일을 열고 스키마를 최신으로 맞춘다.
func OpenEntry(ctx context.Context, path string, tuning ...Tuning) (*EntryStore, error) {
	var t Tuning
	if len(tuning) > 0 {
		t = tuning[0]
	}
	db, err := openPools(ctx, path, migrationsFor("entry"), t)
	if err != nil {
		return nil, err
	}
	return &EntryStore{db: db, writer: newWriter(db.w)}, nil
}

// Close 는 대기 중인 쓰기를 처리한 뒤 닫는다.
func (s *EntryStore) Close() error {
	s.writer.close()
	return s.db.close()
}

// Ping 은 DB 를 읽을 수 있는지 확인한다.
func (s *EntryStore) Ping(ctx context.Context) error {
	_, err := dbs.SelectOne[int](ctx, s.db.r, "SELECT count(*) FROM service_usage", nil)
	return storeError(err)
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
	if errors.Is(err, dbs.ErrNotFound) {
		return model.ErrEntryNotFound
	}
	return storeError(err)
}

func keyParams(serviceID, key string, now time.Time) dbs.P {
	return dbs.P{"service_id": serviceID, "key": key, "now": now.UnixMilli()}
}

// Get 은 유효한 항목의 정보와 값을 돌려준다.
func (s *EntryStore) Get(ctx context.Context, serviceID, key string, now time.Time) (model.Entry, error) {
	row, err := dbs.SelectOne[entryRow](ctx, s.db.r, getSQL, keyParams(serviceID, key, now))
	if err != nil {
		return model.Entry{}, notFound(err)
	}
	meta, err := row.model()
	if err != nil {
		return model.Entry{}, storeError(err)
	}
	return model.Entry{Meta: meta, Value: row.Value}, nil
}

// GetMeta 는 값을 읽지 않고 정보만 돌려준다.
func (s *EntryStore) GetMeta(ctx context.Context, serviceID, key string, now time.Time) (model.EntryMeta, error) {
	row, err := dbs.SelectOne[metaRow](ctx, s.db.r, getMetaSQL, keyParams(serviceID, key, now))
	if err != nil {
		return model.EntryMeta{}, notFound(err)
	}
	meta, err := row.model()
	return meta, storeError(err)
}

// keyRange 는 접두어와 After 를 키의 범위 조건으로 만들고 값을 p 에 담는다.
// 하한은 하나만 둔다. 둘이면 SQLite 가 하나만 탐색 시작점으로 써서 앞의 키를 모두 읽을 수 있다.
func keyRange(column, prefix, after string, p dbs.P) string {
	cond, low := column+" > :low", after
	if prefix == "" {
		p["low"] = low
		return cond
	}
	if prefix > after {
		cond, low = column+" >= :low", prefix
	}
	// 0x7F 는 키에 쓸 수 있는 어떤 문자보다 크다.
	p["low"], p["high"] = low, prefix+"\x7f"
	return cond + " AND " + column + " < :high"
}

// probeLimit 은 태그마다 건수를 셀 때의 상한이다. 그보다 많으면 어느 태그로 읽든 차이가 크지 않다고 본다.
const probeLimit = 1000

// driverTag 는 태그 가운데 해당 항목이 가장 적은 것을 고른다. 태그가 하나면 세지 않는다.
func (s *EntryStore) driverTag(ctx context.Context, req model.ListRequest) (string, error) {
	keys := slices.Sorted(maps.Keys(req.Tags))
	if len(keys) < 2 {
		return strings.Join(keys, ""), nil
	}
	p := dbs.P{"service_id": req.ServiceID, "limit": probeLimit}
	query := `/* entry.probeTag */ SELECT count(*) FROM (SELECT 1 FROM entry_tag INDEXED BY idx_tag_lookup
 WHERE service_id = :service_id AND tag_key = :tag_key AND tag_value = :tag_value
 AND ` + keyRange("entry_key", req.Prefix, req.After, p) + ` LIMIT :limit)`
	best, bestCount := keys[0], probeLimit+1
	for _, k := range keys {
		p["tag_key"], p["tag_value"] = k, req.Tags[k]
		n, err := dbs.SelectOne[int](ctx, s.db.r, query, p)
		if err != nil {
			return "", err
		}
		if n < bestCount {
			best, bestCount = k, n
		}
	}
	return best, nil
}

// listQuery 는 목록 쿼리를 만든다. 태그가 있으면 driver 태그의 인덱스를 키 순서로 읽고 나머지를 확인한다.
func listQuery(req model.ListRequest, driver string) (string, dbs.P) {
	var (
		where []string
		from  = "entry_meta m"
		key   = "m.entry_key"
		p     = dbs.P{"service_id": req.ServiceID, "now": req.Now.UnixMilli(), "limit": req.Limit + 1} // 한 건 더 읽어 뒤가 있는지 확인한다.
	)
	if len(req.Tags) > 0 {
		from = `entry_tag t INDEXED BY idx_tag_lookup
 CROSS JOIN entry_meta m ON m.service_id = t.service_id AND m.entry_key = t.entry_key`
		key = "t.entry_key"
		where = append(where, "t.service_id = :service_id AND t.tag_key = :tag_key AND t.tag_value = :tag_value")
		p["tag_key"], p["tag_value"] = driver, req.Tags[driver]
	} else {
		where = append(where, "m.service_id = :service_id")
	}
	where = append(where, keyRange(key, req.Prefix, req.After, p), alive)
	for i, k := range slices.Sorted(maps.Keys(req.Tags)) {
		if k == driver {
			continue
		}
		n := strconv.Itoa(i)
		where = append(where, `EXISTS (SELECT 1 FROM entry_tag x WHERE x.service_id = m.service_id AND x.entry_key = m.entry_key
 AND x.tag_key = :key`+n+` AND x.tag_value = :value`+n+`)`)
		p["key"+n], p["value"+n] = k, req.Tags[k]
	}
	return "/* entry.list */ SELECT " + metaColumns + " FROM " + from + " WHERE " + strings.Join(where, " AND ") +
		" ORDER BY " + key + " LIMIT :limit", p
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
	query, params := listQuery(req, driver)
	rows, err := dbs.Select[metaRow](ctx, s.db.r, query, params)
	if err != nil {
		return model.ListResult{}, storeError(err)
	}
	var out model.ListResult
	if len(rows) > req.Limit {
		rows, out.More = rows[:req.Limit], true
	}
	for _, row := range rows {
		meta, err := row.model()
		if err != nil {
			return model.ListResult{}, storeError(err)
		}
		out.Entries = append(out.Entries, meta)
	}
	return out, nil
}

type usageRow struct {
	ServiceID string `db:"service_id"`
	Count     int    `db:"entry_count"`
}

const usageSQL = "SELECT service_id, entry_count FROM service_usage WHERE entry_count > 0 ORDER BY service_id"

// Stats 는 서비스별 저장 항목 수를 돌려준다.
func (s *EntryStore) Stats(ctx context.Context) (model.EntryStats, error) {
	out := model.EntryStats{Entries: map[string]int{}}
	rows, err := dbs.Select[usageRow](ctx, s.db.r, usageSQL, nil)
	if err != nil {
		return out, storeError(err)
	}
	for _, r := range rows {
		out.Entries[r.ServiceID] = r.Count
	}
	return out, nil
}
