package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
	"github.com/rcnd-labs/lipot/internal/repository/store/storetest"
)

func open(t *testing.T, path string) *EntryStore {
	t.Helper()
	s, err := OpenEntry(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEntryStore(t *testing.T) {
	storetest.EntryStore(t, func(t *testing.T) (store.EntryStore, func() store.EntryStore) {
		path := filepath.Join(t.TempDir(), "lipot.db")
		s := open(t, path)
		t.Cleanup(func() { _ = s.Close() })
		return s, func() store.EntryStore {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open(t, path)
			return s
		}
	})
}

// writer 를 붙잡아 두고 요청을 쌓으면 한 트랜잭션으로 묶이고, 실패·취소한 요청만 빠진다.
func TestGroupCommit(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "lipot.db"))
	defer func() { _ = s.Close() }()
	var mu sync.Mutex
	var batches []int
	s.writer.onBatch = func(n int) { mu.Lock(); batches = append(batches, n); mu.Unlock() }

	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan error)
	go func() {
		first <- s.writer.do(context.Background(), func(*sql.Tx) error { close(started); <-release; return nil })
	}()
	<-started

	insert := func(id string, fail error) func(*sql.Tx) error {
		return func(tx *sql.Tx) error {
			if _, err := tx.Exec("INSERT INTO service_usage VALUES (?, 1)", id); err != nil {
				return err
			}
			return fail
		}
	}
	boom := errors.New("boom")
	cancelled, cancel := context.WithCancel(context.Background())
	jobs := []*job{
		{ctx: context.Background(), run: insert("ok1", nil), done: make(chan struct{})},
		{ctx: context.Background(), run: insert("failed", boom), done: make(chan struct{})},
		{ctx: cancelled, run: insert("cancelled", nil), done: make(chan struct{})},
		{ctx: context.Background(), run: insert("ok2", nil), done: make(chan struct{})},
	}
	for _, j := range jobs {
		if err := s.writer.enqueue(j); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		<-j.done
	}
	for i, want := range []error{nil, boom, context.Canceled, nil} {
		if !errors.Is(jobs[i].err, want) {
			t.Errorf("job %d: %v, want %v", i, jobs[i].err, want)
		}
	}
	stats, err := s.Stats(context.Background())
	if err != nil || len(stats.Entries) != 2 || stats.Entries["ok1"] != 1 || stats.Entries["ok2"] != 1 {
		t.Errorf("저장된 것: %v %v", stats.Entries, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(batches) != 2 || batches[1] != 4 {
		t.Errorf("묶음: %v", batches)
	}
}

func TestCloseProcessesQueuedWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lipot.db")
	s := open(t, path)
	started, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = s.writer.do(context.Background(), func(*sql.Tx) error { close(started); <-release; return nil })
	}()
	<-started
	queued := &job{ctx: context.Background(), done: make(chan struct{}), run: func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO service_usage VALUES ('queued', 1)")
		return err
	}}
	if err := s.writer.enqueue(queued); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error)
	go func() { closed <- s.Close() }()
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if <-queued.done; queued.err != nil {
		t.Error(queued.err)
	}
	_, err := s.Create(context.Background(), model.CreateRequest{ServiceID: "svc", Key: "a", MaxEntries: 1, Now: storetest.Now})
	if model.CodeOf(err) != model.CodeStoreUnavailable {
		t.Errorf("닫은 뒤 쓰기: %v", err)
	}
	if _, err := s.Get(context.Background(), "svc", "a", storetest.Now); model.CodeOf(err) != model.CodeStoreUnavailable {
		t.Errorf("닫은 뒤 읽기: %v", err)
	}
	again := open(t, path)
	defer func() { _ = again.Close() }()
	if stats, _ := again.Stats(context.Background()); stats.Entries["queued"] != 1 {
		t.Errorf("대기 중이던 쓰기: %v", stats.Entries)
	}
}

func TestOpenSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "lipot.db")
	s := open(t, path)
	defer func() { _ = s.Close() }()
	for name, want := range map[string]os.FileMode{
		filepath.Dir(path): 0o700, path: 0o600, path + "-wal": 0o600,
	} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", filepath.Base(name), info.Mode().Perm(), err, want)
		}
	}
	for pragma, want := range map[string]string{"journal_mode": "wal", "synchronous": "2", "fullfsync": "1"} {
		var got string
		if err := s.db.w.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q %v", pragma, got, err)
		}
	}
	if _, err := s.db.r.Exec("DELETE FROM entry_meta"); err == nil {
		t.Error("읽기 커넥션으로 쓸 수 있다")
	}
}

func TestMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lipot.db")
	s := open(t, path)
	if _, err := s.db.w.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := OpenEntry(context.Background(), path); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("새 스키마: %v", err)
	}

	// 실패한 마이그레이션은 남지 않는다.
	p, err := openPools(context.Background(), filepath.Join(t.TempDir(), "a.db"), fstest.MapFS{
		"migrations/0001_a.sql": {Data: []byte("CREATE TABLE a (x); CREATE TABLE broken (")},
	})
	if err == nil {
		_ = p.close()
		t.Fatal("오류가 없다")
	}
}

// 목록과 purge 가 의도한 인덱스를 쓰고 정렬용 임시 B-tree 를 만들지 않는다.
func TestQueryPlans(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "lipot.db"))
	defer func() { _ = s.Close() }()
	plan := func(query string, args []any) string {
		rows, err := s.db.r.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var a, b, c int
			var detail string
			if err := rows.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			out = append(out, detail)
		}
		return strings.Join(out, "\n")
	}
	tags := map[string]string{"a": "1", "b": "2"}
	for name, c := range map[string]struct {
		req  model.ListRequest
		want string
	}{
		"접두어": {model.ListRequest{Prefix: "a:", Limit: 10}, "SEARCH m USING PRIMARY KEY (service_id=? AND entry_key>"},
		"태그":  {model.ListRequest{Tags: tags, Prefix: "a:", Limit: 10}, "idx_tag_lookup (service_id=? AND tag_key=? AND tag_value=? AND entry_key>"},
	} {
		c.req.Now = storetest.Now
		driver, err := s.driverTag(context.Background(), c.req)
		if err != nil {
			t.Fatal(err)
		}
		query, args := listQuery(c.req, driver)
		if got := plan(query, args); !strings.Contains(got, c.want) || strings.Contains(got, "TEMP B-TREE FOR ORDER BY") {
			t.Errorf("%s:\n%s", name, got)
		}
	}
}

// 하한은 접두어와 After 가운데 뒤의 것 하나이다.
func TestKeyRange(t *testing.T) {
	for _, c := range []struct{ prefix, after, cond, low string }{
		{"", "", "k > ?", ""},
		{"b:", "", "k >= ? AND k < ?", "b:"},
		{"b:", "b:5", "k > ? AND k < ?", "b:5"},
		{"b:", "b:", "k > ? AND k < ?", "b:"},
		{"b:", "c", "k > ? AND k < ?", "c"},
	} {
		cond, args := keyRange("k", c.prefix, c.after)
		if cond != c.cond || args[0] != c.low {
			t.Errorf("%q %q: %s %v", c.prefix, c.after, cond, args)
		}
	}
}

func TestDriverTagPicksSmallest(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "lipot.db"))
	defer func() { _ = s.Close() }()
	for i, group := range []string{"rare", "common", "common"} {
		if _, err := s.Create(context.Background(), model.CreateRequest{
			ServiceID: "svc", Key: fmt.Sprint("k", i), MaxEntries: 10, Now: storetest.Now,
			Tags: map[string]string{"a": "all", "z": group},
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.driverTag(context.Background(), model.ListRequest{ServiceID: "svc", Tags: map[string]string{"a": "all", "z": "rare"}})
	if err != nil || got != "z" {
		t.Errorf("driver = %q %v", got, err)
	}
}
