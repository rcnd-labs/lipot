// Package entries 는 항목의 업무 규칙(키·태그·크기 검증, TTL 계산, sliding, 키 발급)이다.
// 전송 방식은 알지 못한다.
package entries

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"hash/crc32"
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

const (
	DefaultLimit = 100  // 목록의 기본 건수
	MaxLimit     = 1000 // 목록의 최대 건수

	maxTags    = 10
	keyRetries = 3 // 발급한 키가 겹칠 때 다시 발급하는 횟수
)

var (
	keyPattern      = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,256}$`)
	tagKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	tagValuePattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

	castagnoli = crc32.MakeTable(crc32.Castagnoli)
)

// Settings 는 현재 설정을 준다.
type Settings interface{ Current() *model.Snapshot }

// Target 은 요청이 가리키는 서비스와 시각이다. 시각은 요청마다 한 번 정한다.
type Target struct {
	ServiceID string
	Actor     model.Actor
	Now       time.Time
}

// CreateInput 은 생성 요청이다. Key 가 비어 있으면 발급한다.
type CreateInput struct {
	Target
	Key   string
	Value []byte
	TTL   *time.Duration // nil 이면 서비스의 기본 TTL, 0 이면 무제한
	Tags  map[string]string
}

// UpdateInput 은 갱신 요청이다.
type UpdateInput struct {
	Target
	Key     string
	Version int64 // 마지막으로 받은 버전
	Value   []byte
	TTL     *time.Duration     // nil 이면 지정하지 않음
	Tags    *map[string]string // nil 이면 그대로, 빈 값이면 모두 제거
}

// ListInput 은 목록 요청이다. Prefix 와 Tags 가운데 하나 이상이 있어야 한다.
type ListInput struct {
	Target
	Prefix *string
	Tags   map[string]string
	Limit  *int // nil 이면 DefaultLimit
	Cursor string
}

// ListOutput 은 목록 결과이다. NextCursor 가 비어 있으면 끝이다.
type ListOutput struct {
	Entries    []model.EntryMeta
	NextCursor string
}

// Manager 는 상태를 갖지 않는다. 키 중복·상한·버전은 저장소의 단일 연산이 확인한다.
type Manager struct {
	store    store.EntryStore
	settings Settings
	newKey   func(now time.Time) (string, error)
}

func New(s store.EntryStore, settings Settings) *Manager {
	return &Manager{store: s, settings: settings, newKey: newULID}
}

// newULID 는 순서를 예측하기 어려운 ULID 를 만든다.
func newULID(now time.Time) (string, error) {
	id, err := ulid.New(ulid.Timestamp(now), rand.Reader)
	return id.String(), err
}

func bad(message string) error { return model.NewError(model.CodeBadRequest, message) }

// Service 는 설정에 등록한 서비스이다. 없으면 SERVICE_MISMATCH 이다.
func (m *Manager) Service(id string) (*model.Service, error) {
	if svc, ok := m.settings.Current().Services[id]; ok {
		return svc, nil
	}
	return nil, model.NewError(model.CodeServiceMismatch, "service is not registered")
}

func validKey(key string) error {
	if !keyPattern.MatchString(key) || key == "." || key == ".." {
		return bad("invalid key")
	}
	return nil
}

func validTags(tags map[string]string) error {
	if len(tags) > maxTags {
		return bad("too many tags")
	}
	for k, v := range tags {
		if !tagKeyPattern.MatchString(k) || !tagValuePattern.MatchString(v) {
			return bad("invalid tag")
		}
	}
	return nil
}

func validSize(svc *model.Service, value []byte) error {
	if len(value) > svc.MaxValueBytes {
		return model.NewError(model.CodeValueTooLarge, "value is too large")
	}
	return nil
}

// Create 는 새 항목을 만든다.
func (m *Manager) Create(ctx context.Context, in CreateInput) (model.EntryMeta, error) {
	svc, err := m.Service(in.ServiceID)
	if err != nil {
		return model.EntryMeta{}, err
	}
	if in.Key != "" {
		if err := validKey(in.Key); err != nil {
			return model.EntryMeta{}, err
		}
	}
	if err := errors.Join(validTags(in.Tags), validSize(svc, in.Value)); err != nil {
		return model.EntryMeta{}, err
	}
	ttl := svc.DefaultTTL
	if in.TTL != nil {
		switch ttl = *in.TTL; {
		case ttl == 0 && !svc.AllowNoExpiry:
			return model.EntryMeta{}, bad("no expiry is not allowed for this service")
		case ttl < 0 || ttl > svc.MaxTTL:
			return model.EntryMeta{}, bad("ttl is out of range")
		}
	}
	req := model.CreateRequest{
		ServiceID: svc.ID, Key: in.Key, Value: in.Value, ValueChecksum: crc32.Checksum(in.Value, castagnoli),
		Tags: in.Tags, TTL: ttl, MaxEntries: svc.MaxEntries, CreatedBy: in.Actor, Now: in.Now,
	}
	if in.Key != "" {
		return m.store.Create(ctx, req)
	}
	for range keyRetries {
		if req.Key, err = m.newKey(in.Now); err != nil {
			return model.EntryMeta{}, model.Wrap(model.CodeInternal, "cannot issue a key", err)
		}
		meta, err := m.store.Create(ctx, req)
		if !errors.Is(err, model.ErrKeyExists) {
			return meta, err
		}
	}
	return model.EntryMeta{}, model.NewError(model.CodeInternal, "cannot issue a key")
}

// check 는 서비스와 키를 확인한다.
func (m *Manager) check(serviceID, key string) error {
	if _, err := m.Service(serviceID); err != nil {
		return err
	}
	return validKey(key)
}

// Get 은 값을 조회한다. 수명을 연장하지 않는다.
func (m *Manager) Get(ctx context.Context, t Target, key string) (model.Entry, error) {
	if err := m.check(t.ServiceID, key); err != nil {
		return model.Entry{}, err
	}
	return m.store.Get(ctx, t.ServiceID, key, t.Now)
}

// GetMeta 는 값을 뺀 정보를 조회한다. 수명을 연장하지 않는다.
func (m *Manager) GetMeta(ctx context.Context, t Target, key string) (model.EntryMeta, error) {
	if err := m.check(t.ServiceID, key); err != nil {
		return model.EntryMeta{}, err
	}
	return m.store.GetMeta(ctx, t.ServiceID, key, t.Now)
}

// Delete 는 항목을 지운다.
func (m *Manager) Delete(ctx context.Context, t Target, key string) error {
	if err := m.check(t.ServiceID, key); err != nil {
		return err
	}
	return m.store.Delete(ctx, t.ServiceID, key, t.Now)
}

// List 는 접두어와 태그를 모두 만족하는 항목의 정보를 키 순서로 돌려준다.
func (m *Manager) List(ctx context.Context, in ListInput) (ListOutput, error) {
	if _, err := m.Service(in.ServiceID); err != nil {
		return ListOutput{}, err
	}
	req := model.ListRequest{ServiceID: in.ServiceID, Tags: in.Tags, Limit: DefaultLimit, Now: in.Now}
	if in.Prefix != nil {
		if !keyPattern.MatchString(*in.Prefix) {
			return ListOutput{}, bad("invalid prefix")
		}
		req.Prefix = *in.Prefix
	}
	if req.Prefix == "" && len(in.Tags) == 0 {
		return ListOutput{}, bad("prefix or tag is required")
	}
	if err := validTags(in.Tags); err != nil {
		return ListOutput{}, err
	}
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > MaxLimit {
			return ListOutput{}, bad("limit is out of range")
		}
		req.Limit = *in.Limit
	}
	if in.Cursor != "" {
		after, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		if err != nil || !keyPattern.Match(after) {
			return ListOutput{}, bad("invalid cursor")
		}
		req.After = string(after)
	}
	res, err := m.store.List(ctx, req)
	if err != nil {
		return ListOutput{}, err
	}
	out := ListOutput{Entries: res.Entries}
	if res.More && len(res.Entries) > 0 {
		out.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(res.Entries[len(res.Entries)-1].Key))
	}
	return out, nil
}

// Update 는 버전이 같을 때 값을 교체한다. sliding 서비스는 만료시각도 연장한다.
func (m *Manager) Update(ctx context.Context, in UpdateInput) (model.EntryMeta, error) {
	svc, err := m.Service(in.ServiceID)
	if err != nil {
		return model.EntryMeta{}, err
	}
	if err := validKey(in.Key); err != nil {
		return model.EntryMeta{}, err
	}
	if in.Version < 1 {
		return model.EntryMeta{}, bad("invalid version")
	}
	if in.Tags != nil {
		if err := validTags(*in.Tags); err != nil {
			return model.EntryMeta{}, err
		}
	}
	if err := validSize(svc, in.Value); err != nil {
		return model.EntryMeta{}, err
	}
	req := model.UpdateRequest{
		ServiceID: svc.ID, Key: in.Key, ExpectedVersion: in.Version, Value: in.Value,
		ValueChecksum: crc32.Checksum(in.Value, castagnoli), Tags: in.Tags, ApplyExpiry: svc.SlidingTTL,
		UpdatedBy: in.Actor, Now: in.Now,
	}
	if in.TTL != nil {
		switch {
		case !svc.SlidingTTL:
			return model.EntryMeta{}, bad("ttl cannot be changed on update for this service")
		case *in.TTL <= 0 || *in.TTL > svc.MaxTTL:
			return model.EntryMeta{}, bad("ttl is out of range")
		}
		req.TTL = *in.TTL
	}
	return m.store.Update(ctx, req)
}

// TouchInput 은 TTL 연장 요청이다. TTL 이 nil 이면 저장된 TTL 을 쓴다.
type TouchInput struct {
	Target
	Key string
	TTL *time.Duration
}

// Touch 는 값과 버전을 두고 만료시각을 옮긴다. sliding 설정과 무관하다.
func (m *Manager) Touch(ctx context.Context, in TouchInput) (model.EntryMeta, error) {
	svc, err := m.Service(in.ServiceID)
	if err != nil {
		return model.EntryMeta{}, err
	}
	if err := validKey(in.Key); err != nil {
		return model.EntryMeta{}, err
	}
	req := model.TouchRequest{ServiceID: svc.ID, Key: in.Key, Now: in.Now}
	if in.TTL != nil {
		if *in.TTL <= 0 || *in.TTL > svc.MaxTTL {
			return model.EntryMeta{}, bad("ttl is out of range")
		}
		req.TTL = *in.TTL
	}
	return m.store.Touch(ctx, req)
}

// purgeBatch 는 한 번의 저장소 쓰기로 지우는 최대 건수이다. 가득 찬 묶음 뒤에는 그 묶음에 걸린
// 시간만큼 쉰다. 정리가 쓰기를 차지하는 시간을 절반 아래로 두어 다른 쓰기의 지연을 줄인다.
const purgeBatch = 100

// PurgeOptions 는 정리의 범위이다.
type PurgeOptions struct {
	Now time.Time
	// RemovedServices 가 true 면 설정에 없는 서비스의 항목(무제한 포함)도 지운다.
	RemovedServices bool
}

// PurgeResult 는 지운 수이다.
type PurgeResult struct{ Entries int }

// Purge 는 만료된 항목을 모두 지운다. ctx 가 취소되면 진행 중인 묶음까지만 지우고 끝낸다.
func (m *Manager) Purge(ctx context.Context, opts PurgeOptions) (PurgeResult, error) {
	var res PurgeResult
	batches := func(purge func(context.Context) (int, error)) error {
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			// 시작한 묶음은 끝까지 지운다.
			started := time.Now()
			n, err := purge(context.WithoutCancel(ctx))
			res.Entries += n
			if err != nil || n < purgeBatch {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Since(started)):
			}
		}
	}
	err := batches(func(ctx context.Context) (int, error) { return m.store.PurgeExpired(ctx, opts.Now, purgeBatch) })
	if err == nil && opts.RemovedServices {
		err = batches(func(ctx context.Context) (int, error) {
			// 지우는 동안 다시 등록한 서비스는 남기도록 묶음마다 설정을 읽는다.
			keep := slices.Collect(maps.Keys(m.settings.Current().Services))
			return m.store.PurgeServices(ctx, keep, purgeBatch)
		})
	}
	return res, err
}
