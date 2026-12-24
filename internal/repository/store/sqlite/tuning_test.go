package sqlite

import (
	"path/filepath"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dbs"
)

func TestTuning(t *testing.T) {
	s, err := OpenEntry(t.Context(), filepath.Join(t.TempDir(), "a.db"), Tuning{ReadConns: 3, MmapBytes: 1 << 24, CacheBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	// PRAGMA 는 값을 한 열로 돌려준다.
	type mmap struct {
		Value int64 `db:"mmap_size"`
	}
	type cache struct {
		Value int64 `db:"cache_size"`
	}
	m, err := dbs.SelectOne[mmap](t.Context(), s.db.r, "PRAGMA mmap_size", nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := dbs.SelectOne[cache](t.Context(), s.db.r, "PRAGMA cache_size", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Value != 1<<24 || c.Value != -8192 {
		t.Errorf("mmap_size=%d cache_size=%d", m.Value, c.Value)
	}
	if got := s.db.r.Stats().MaxOpenConnections; got != 3 {
		t.Errorf("읽기 커넥션 %d, want 3", got)
	}
}
