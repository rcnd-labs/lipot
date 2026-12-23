package entries

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// fake 는 받은 요청을 기록한다. 쓰지 않는 메서드는 nil 인터페이스에 맡긴다.
type fake struct {
	store.EntryStore
	created []model.CreateRequest
	updated []model.UpdateRequest
	listed  []model.ListRequest
	exists  map[string]bool
	more    bool
}

func (f *fake) Create(_ context.Context, r model.CreateRequest) (model.EntryMeta, error) {
	f.created = append(f.created, r)
	if f.exists[r.Key] {
		return model.EntryMeta{}, model.ErrKeyExists
	}
	return model.EntryMeta{Key: r.Key}, nil
}

func (f *fake) Update(_ context.Context, r model.UpdateRequest) (model.EntryMeta, error) {
	f.updated = append(f.updated, r)
	return model.EntryMeta{Key: r.Key}, nil
}

func (f *fake) List(_ context.Context, r model.ListRequest) (model.ListResult, error) {
	f.listed = append(f.listed, r)
	return model.ListResult{Entries: []model.EntryMeta{{Key: "a:1"}, {Key: "a:2"}}, More: f.more}, nil
}

type fixed struct{ s *model.Snapshot }

func (f fixed) Current() *model.Snapshot { return f.s }

func setup(sliding, noExpiry bool) (*Manager, *fake) {
	f := &fake{exists: map[string]bool{}}
	return New(f, fixed{&model.Snapshot{Services: map[string]*model.Service{"svc": {
		ID: "svc", DefaultTTL: time.Hour, MaxTTL: 2 * time.Hour, MaxValueBytes: 4, MaxEntries: 7,
		SlidingTTL: sliding, AllowNoExpiry: noExpiry,
	}}}}), f
}

var at = Target{ServiceID: "svc", Now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Actor: model.Actor{AppID: "app"}}

func code(t *testing.T, what string, err error, want model.Code) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
		return
	}
	if err == nil || model.CodeOf(err) != want {
		t.Errorf("%s: %v, want %s", what, err, want)
	}
}

func TestCreateRules(t *testing.T) {
	m, f := setup(false, false)
	ok := CreateInput{Target: at, Key: "config:a", Value: []byte("1234"), Tags: map[string]string{"env": "dev"}}
	_, err := m.Create(t.Context(), ok)
	code(t, "기본", err, "")
	got := f.created[0]
	// CRC32C("1234") = 0xf63af4ee
	if got.TTL != time.Hour || got.MaxEntries != 7 || got.ValueChecksum != 0xf63af4ee || got.CreatedBy.AppID != "app" {
		t.Errorf("저장 요청: %+v", got)
	}
	eleven := map[string]string{}
	for k := range strings.SplitSeq("abcdefghijk", "") {
		eleven[k] = "1"
	}
	for name, c := range map[string]struct {
		edit func(*CreateInput)
		want model.Code
	}{
		"미등록 서비스":   {func(in *CreateInput) { in.ServiceID = "none" }, model.CodeServiceMismatch},
		"점 하나 키":    {func(in *CreateInput) { in.Key = "." }, model.CodeBadRequest},
		"점 두 개 키":   {func(in *CreateInput) { in.Key = ".." }, model.CodeBadRequest},
		"슬래시 키":     {func(in *CreateInput) { in.Key = "a/b" }, model.CodeBadRequest},
		"긴 키":       {func(in *CreateInput) { in.Key = strings.Repeat("a", 257) }, model.CodeBadRequest},
		"최대 길이 키":   {func(in *CreateInput) { in.Key = strings.Repeat("a", 256) }, ""},
		"큰 값":       {func(in *CreateInput) { in.Value = []byte("12345") }, model.CodeValueTooLarge},
		"빈 값":       {func(in *CreateInput) { in.Value = nil }, ""},
		"태그 11개":    {func(in *CreateInput) { in.Tags = eleven }, model.CodeBadRequest},
		"태그 값 없음":   {func(in *CreateInput) { in.Tags = map[string]string{"a": ""} }, model.CodeBadRequest},
		"긴 태그 키":    {func(in *CreateInput) { in.Tags = map[string]string{strings.Repeat("a", 65): "1"} }, model.CodeBadRequest},
		"무제한 불가":    {func(in *CreateInput) { in.TTL = new(time.Duration(0)) }, model.CodeBadRequest},
		"최대 TTL":    {func(in *CreateInput) { in.TTL = new(2 * time.Hour) }, ""},
		"최대 TTL 초과": {func(in *CreateInput) { in.TTL = new(2*time.Hour + time.Second) }, model.CodeBadRequest},
	} {
		in := ok
		c.edit(&in)
		_, err := m.Create(t.Context(), in)
		code(t, name, err, c.want)
	}

	m, f = setup(false, true)
	in := ok
	in.TTL = new(time.Duration(0))
	_, err = m.Create(t.Context(), in)
	code(t, "허용한 무제한", err, "")
	if f.created[0].TTL != 0 {
		t.Errorf("TTL: %v", f.created[0].TTL)
	}
}

func TestIssuedKey(t *testing.T) {
	m, f := setup(false, false)
	meta, err := m.Create(t.Context(), CreateInput{Target: at})
	if err != nil || len(meta.Key) != 26 {
		t.Fatalf("발급한 키: %q %v", meta.Key, err)
	}

	keys := []string{"dup", "dup", "free"}
	m.newKey = func(time.Time) (string, error) { k := keys[0]; keys = keys[1:]; return k, nil }
	f.exists["dup"] = true
	meta, err = m.Create(t.Context(), CreateInput{Target: at})
	if err != nil || meta.Key != "free" {
		t.Errorf("겹치면 다시 발급: %q %v", meta.Key, err)
	}

	m.newKey = func(time.Time) (string, error) { return "dup", nil }
	f.created = nil
	_, err = m.Create(t.Context(), CreateInput{Target: at})
	code(t, "계속 겹침", err, model.CodeInternal)
	if len(f.created) != keyRetries {
		t.Errorf("시도: %d", len(f.created))
	}
}

func TestUpdateRules(t *testing.T) {
	in := UpdateInput{Target: at, Key: "a", Version: 1, Value: []byte("v")}
	for _, sliding := range []bool{true, false} {
		m, f := setup(sliding, false)
		_, err := m.Update(t.Context(), in)
		code(t, "기본", err, "")
		if f.updated[0].ApplyExpiry != sliding || f.updated[0].TTL != 0 {
			t.Errorf("sliding=%v: %+v", sliding, f.updated[0])
		}
		withTTL := func(d time.Duration, want model.Code) {
			x := in
			x.TTL = new(d)
			_, err := m.Update(t.Context(), x)
			code(t, d.String(), err, want)
		}
		withTTL(0, model.CodeBadRequest)
		withTTL(3*time.Hour, model.CodeBadRequest)
		if sliding {
			withTTL(time.Minute, "")
		} else {
			withTTL(time.Minute, model.CodeBadRequest)
		}
		bad := in
		bad.Version = 0
		_, err = m.Update(t.Context(), bad)
		code(t, "버전 0", err, model.CodeBadRequest)
	}
}

func TestListRules(t *testing.T) {
	m, f := setup(false, false)
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	out, err := m.List(t.Context(), ListInput{Target: at, Prefix: str("a:")})
	if err != nil || out.NextCursor != "" || f.listed[0].Limit != DefaultLimit {
		t.Fatalf("기본: %+v %v %+v", out, err, f.listed)
	}
	f.more = true
	out, err = m.List(t.Context(), ListInput{Target: at, Prefix: str("a:"), Limit: num(2)})
	code(t, "이어 받기", err, "")
	_, err = m.List(t.Context(), ListInput{Target: at, Prefix: str("a:"), Cursor: out.NextCursor})
	code(t, "cursor", err, "")
	if last := f.listed[len(f.listed)-1]; last.After != "a:2" {
		t.Errorf("After: %q", last.After)
	}
	for name, in := range map[string]ListInput{
		"조건 없음":      {},
		"빈 접두어":      {Prefix: str("")},
		"접두어 문자":     {Prefix: str("a%")},
		"limit 0":    {Prefix: str("a"), Limit: num(0)},
		"limit 1001": {Prefix: str("a"), Limit: num(1001)},
		"cursor":     {Prefix: str("a"), Cursor: "!!"},
		"cursor 내용":  {Prefix: str("a"), Cursor: base64.RawURLEncoding.EncodeToString([]byte("a b"))},
		"태그 값":       {Tags: map[string]string{"a": "b c"}},
	} {
		in.Target = at
		_, err := m.List(t.Context(), in)
		code(t, name, err, model.CodeBadRequest)
	}
}
