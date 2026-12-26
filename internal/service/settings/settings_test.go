package settings

import (
	"errors"
	"testing"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

func TestReload(t *testing.T) {
	first := &model.Snapshot{Server: model.ServerSettings{Listen: ":1"}, MaxValueBytes: 1}
	var next *model.Snapshot
	var fail error
	m := New(first, func() (*model.Snapshot, error) { return next, fail })

	fail = errors.New("broken")
	if _, err := m.Reload(); model.CodeOf(err) != model.CodeConfigInvalid || !errors.Is(err, fail) {
		t.Fatalf("실패: %v", err)
	}
	if m.Current() != first {
		t.Fatal("실패하면 기존 설정을 유지한다")
	}

	fail = nil
	next = &model.Snapshot{Server: model.ServerSettings{Listen: ":2"}, MaxValueBytes: 2,
		ReadCache: model.ReadCacheSettings{Enabled: true}}
	warnings, err := m.Reload()
	if err != nil || len(warnings) != 2 {
		t.Fatalf("warnings=%v err=%v", warnings, err)
	}
	if got := m.Current(); got.Server.Listen != ":1" || got.ReadCache.Enabled || got.MaxValueBytes != 2 {
		t.Errorf("구조 항목은 유지하고 나머지는 반영한다: %+v %d", got.Server, got.MaxValueBytes)
	}
}
