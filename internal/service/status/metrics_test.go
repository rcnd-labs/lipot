package status

import (
	"errors"
	"strings"
	"testing"

	"context"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

type counter map[string]int

func (c counter) Stats(context.Context) (model.EntryStats, error) {
	return model.EntryStats{Entries: c}, nil
}

func TestStoreErrorsAndEntries(t *testing.T) {
	m := New()
	m.storeError("entry", "create", model.ErrKeyExists) // 업무 결과는 세지 않는다
	m.storeError("entry", "create", nil)
	m.storeError("entry", "create", model.Wrap(model.CodeStoreUnavailable, "x", errors.New("disk")))
	m.storeError("token", "issue", errors.New("boom"))

	var out strings.Builder
	if err := m.Write(context.Background(), &out, counter{"b": 2, "a": 1}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"lipot_entries{service_id=\"a\"} 1\nlipot_entries{service_id=\"b\"} 2\n",
		`lipot_store_errors_total{store="entry",op="create"} 1`,
		`lipot_store_errors_total{store="token",op="issue"} 1`,
		`lipot_purge_deleted_total{kind="token"} 0`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("없다: %s\n%s", want, out.String())
		}
	}
}
