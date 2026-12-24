package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dbs"
)

func TestTuning(t *testing.T) {
	s, err := OpenEntry(t.Context(), filepath.Join(t.TempDir(), "a.db"), Tuning{ReadConns: 3, CacheBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	// PRAGMA 는 값을 한 열로 돌려준다.
	type cache struct {
		Value int64 `db:"cache_size"`
	}
	c, err := dbs.SelectOne[cache](t.Context(), s.db.r, "PRAGMA cache_size", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Value != -8192 {
		t.Errorf("cache_size=%d", c.Value)
	}
	if got := s.db.r.Stats().MaxOpenConnections; got != 3 {
		t.Errorf("읽기 커넥션 %d, want 3", got)
	}
}
