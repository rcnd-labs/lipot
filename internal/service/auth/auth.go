// Package auth 는 API Key 확인, Token 발급·검증·폐기와 Token 캐시를 맡는다. HTTP 를 모른다.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

// Group 은 권한을 나누는 API 묶음이다.
type Group int

const (
	GroupService Group = iota // 서비스 Token, 경로의 서비스 ID 일치
	GroupAdmin                // admin Token
	GroupSelf                 // 유효한 Token 이면 된다 (자신의 Token 폐기)
)

// warnInterval 은 같은 Token 의 App ID 중복 경고를 남기는 간격이다.
const warnInterval = time.Minute

// tokenBytes 는 Token 의 난수 크기이다.
const tokenBytes = 32

var idPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

var (
	errKey        = model.NewError(model.CodeAPIKeyInvalid, "api key is invalid")
	errInvalid    = model.NewError(model.CodeTokenInvalid, "token is invalid")
	errExpired    = model.NewError(model.CodeTokenExpired, "token is expired")
	errReplaced   = model.NewError(model.CodeTokenReplaced, "token is replaced by another instance")
	errPermission = model.NewError(model.CodePermissionDenied, "permission denied")
	errService    = model.NewError(model.CodeServiceMismatch, "service does not match")
)

// Settings 는 현재 설정을 준다.
type Settings interface{ Current() *model.Snapshot }

// Authenticator 는 Token 을 발급하고 확인한다.
type Authenticator struct {
	tokens   store.TokenStore
	settings Settings
	// change 는 저장소의 변경과 캐시 반영을 한 번에 하나씩 하게 한다.
	// (먼저 커밋한 발급이 나중에 캐시에 반영되어 폐기된 Token 이 살아나는 것을 막는다)
	change sync.Mutex
	cache  cache
}

// New 는 저장된 유효한 Token 을 캐시에 적재한다.
func New(ctx context.Context, tokens store.TokenStore, settings Settings, now time.Time) (*Authenticator, error) {
	a := &Authenticator{tokens: tokens, settings: settings, cache: cache{records: map[string]model.TokenRecord{}, warned: map[string]time.Time{}}}
	records, err := tokens.LoadActive(ctx, now)
	if err != nil {
		return nil, err
	}
	for _, r := range records {
		a.cache.set(r)
	}
	return a, nil
}

// findKey 는 secret 과 같은 Key 를 찾는다. 걸린 시간으로 Key 를 알 수 없게 전체를 끝까지 비교한다.
func findKey(s *model.Snapshot, secret string) (found model.ServiceKey, ok bool) {
	want := sha256.Sum256([]byte(secret))
	compare := func(k model.APIKey, serviceID string) {
		got := sha256.Sum256([]byte(k.Secret))
		if subtle.ConstantTimeCompare(want[:], got[:]) == 1 && k.Enabled {
			found, ok = model.ServiceKey{Key: k, ServiceID: serviceID}, true
		}
	}
	for _, k := range s.ServiceKeys {
		compare(k.Key, k.ServiceID)
	}
	for _, k := range s.AdminKeys {
		compare(k, "")
	}
	return found, ok
}

// IssueToken 은 apiKey 를 확인하고 Token 을 발급한다.
// kind 는 요청을 받은 포트의 Token 종류이며, 다른 종류의 Key 는 거부한다.
func (a *Authenticator) IssueToken(ctx context.Context, apiKey, appID, instanceID string, kind model.TokenKind, now time.Time) (model.TokenRecord, error) {
	var none model.TokenRecord
	if !idPattern.MatchString(appID) || !idPattern.MatchString(instanceID) {
		return none, model.NewError(model.CodeBadRequest, "invalid app_id or instance_id")
	}
	s := a.settings.Current()
	key, ok := findKey(s, apiKey)
	keyKind := model.TokenService
	if key.ServiceID == "" {
		keyKind = model.TokenAdmin
	}
	if !ok || keyKind != kind {
		logs.WarnContext(ctx, "인증 실패: API Key", logs.Any("app_id", appID), logs.Any("instance_id", instanceID), logs.Any("key_id", key.Key.ID))
		return none, errKey
	}
	maxApps := 0
	if kind == model.TokenService {
		svc := s.Services[key.ServiceID]
		if svc == nil {
			return none, errKey
		}
		maxApps = svc.MaxApps
	}

	raw := make([]byte, tokenBytes)
	_, _ = rand.Read(raw) // 실패하지 않는다
	expires := now.Add(s.TokenTTL)
	record := model.TokenRecord{
		Token: base64.RawURLEncoding.EncodeToString(raw), Kind: kind, ServiceID: key.ServiceID,
		AppID: appID, InstanceID: instanceID, KeyID: key.Key.ID, Status: model.TokenActive,
		IssuedAt: now, ExpiresAt: expires, OrigExpiresAt: expires,
	}

	a.change.Lock()
	defer a.change.Unlock()
	res, err := a.tokens.Issue(ctx, model.IssueRequest{Record: record, MaxApps: maxApps, ReplacedGrace: s.ReplacedGrace, Now: now})
	if err != nil {
		return none, err
	}
	for _, old := range res.Replaced {
		a.cache.set(old)
		if old.Status == model.TokenReplaced && now.Before(old.OrigExpiresAt) {
			logs.InfoContext(ctx, "같은 App ID 의 다른 인스턴스가 로그인했다", logs.Any("service_id", old.ServiceID),
				logs.Any("app_id", old.AppID), logs.Any("old_instance_id", old.InstanceID), logs.Any("instance_id", instanceID))
		}
	}
	a.cache.set(res.Issued)
	return res.Issued, nil
}

// Authenticate 는 Token 의 상태와, 발급한 Key 가 지금 설정에서 유효한지를 확인한다.
func (a *Authenticator) Authenticate(ctx context.Context, token string, now time.Time) (model.Principal, error) {
	var none model.Principal
	r, ok := a.cache.get(token)
	if !ok {
		stored, err := a.tokens.Get(ctx, token)
		if errors.Is(err, model.ErrTokenNotFound) {
			return none, errInvalid
		}
		if err != nil {
			return none, err
		}
		r = a.cache.add(stored) // 그 사이의 변경을 덮어쓰지 않는다
	}

	switch {
	case r.Status == model.TokenRevoked:
		return none, errInvalid
	case r.Status == model.TokenReplaced && !now.Before(r.ExpiresAt) && now.Before(r.OrigExpiresAt):
		if a.cache.shouldWarn(token, now) {
			logs.WarnContext(ctx, "교체된 Token 의 요청: App ID 중복이 의심된다", logs.Any("service_id", r.ServiceID),
				logs.Any("app_id", r.AppID), logs.Any("instance_id", r.InstanceID))
		}
		return none, errReplaced
	case !now.Before(r.ExpiresAt):
		return none, errExpired
	}

	key, ok := a.settings.Current().KeyIndex[r.KeyID]
	if !ok || !key.Key.Enabled || key.ServiceID != r.ServiceID {
		return none, errInvalid
	}
	return model.Principal{Kind: r.Kind, ServiceID: r.ServiceID, AppID: r.AppID, InstanceID: r.InstanceID, KeyID: r.KeyID, Token: r.Token}, nil
}

// Authorize 는 p 가 group 의 API 를 pathServiceID 에 호출할 수 있는지 확인한다.
func (a *Authenticator) Authorize(p model.Principal, group Group, pathServiceID string) error {
	switch group {
	case GroupSelf:
		return nil
	case GroupAdmin:
		if p.Kind != model.TokenAdmin {
			return errPermission
		}
		return nil
	}
	if p.Kind != model.TokenService {
		return errPermission
	}
	if p.ServiceID != pathServiceID {
		return errService
	}
	return nil
}

// Revoke 는 요청에 쓴 Token 을 폐기한다.
func (a *Authenticator) Revoke(ctx context.Context, p model.Principal, now time.Time) error {
	a.change.Lock()
	defer a.change.Unlock()
	if err := a.tokens.Revoke(ctx, p.Token, now); err != nil {
		if errors.Is(err, model.ErrTokenNotFound) {
			return errInvalid
		}
		return err
	}
	if r, ok := a.cache.get(p.Token); ok {
		r.Status = model.TokenRevoked
		a.cache.set(r)
	}
	return nil
}

// Fingerprint 는 로그에서 Token 을 구분하는 값이다. 원문을 알 수 없다.
func Fingerprint(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:4])
}

// AppInfo 는 App ID 의 Token 하나와 지금의 상태이다.
type AppInfo struct {
	Record model.TokenRecord
	Status string // active, expired, replaced, revoked
}

var errUnknownService = model.NewError(model.CodeServiceMismatch, "service is not registered")

func (a *Authenticator) checkService(id string) error {
	if _, ok := a.settings.Current().Services[id]; !ok {
		return errUnknownService
	}
	return nil
}

func state(r model.TokenRecord, now time.Time) string {
	switch {
	case r.Status == model.TokenRevoked:
		return string(model.TokenRevoked)
	case !now.Before(r.OrigExpiresAt), r.Status == model.TokenActive && !now.Before(r.ExpiresAt):
		return "expired"
	}
	return string(r.Status)
}

// ListApps 는 서비스의 App ID 별 Token 목록이다. includeInactive 가 아니면 유효한 것만 돌려준다.
func (a *Authenticator) ListApps(ctx context.Context, serviceID string, includeInactive bool, now time.Time) ([]AppInfo, error) {
	if err := a.checkService(serviceID); err != nil {
		return nil, err
	}
	records, err := a.tokens.ListApps(ctx, serviceID, includeInactive, now)
	if err != nil {
		return nil, err
	}
	apps := make([]AppInfo, len(records))
	for i, r := range records {
		apps[i] = AppInfo{Record: r, Status: state(r, now)}
	}
	return apps, nil
}

// RevokeApp 은 App ID 의 쓸 수 있는 Token 을 모두 폐기한다. 바로 적용된다.
func (a *Authenticator) RevokeApp(ctx context.Context, serviceID, appID string, now time.Time) error {
	if err := a.checkService(serviceID); err != nil {
		return err
	}
	a.change.Lock()
	defer a.change.Unlock()
	revoked, err := a.tokens.RevokeApp(ctx, model.TokenService, serviceID, appID, now)
	if err != nil {
		return err
	}
	for _, r := range revoked {
		a.cache.set(r)
	}
	return nil
}

// purgeBatch 는 한 번의 저장소 쓰기로 지우는 최대 Token 수이다.
const purgeBatch = 500

// PurgeTokens 는 만료된 Token 을 지운다. 만료된 Token 의 요청에 TOKEN_EXPIRED 로 답할 수 있게,
// 원래 만료시각에서 Token 유효기간만큼 더 지난 것을 지운다.
func (a *Authenticator) PurgeTokens(ctx context.Context, now time.Time) (int, error) {
	olderThan := now.Add(-a.settings.Current().TokenTTL)
	total := 0
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := a.tokens.PurgeExpired(context.WithoutCancel(ctx), olderThan, purgeBatch)
		total += n
		if err != nil {
			return total, err
		}
		if n < purgeBatch {
			break
		}
	}
	a.cache.drop(olderThan, now)
	return total, nil
}

// cache 는 Token 의 메모리 사본이다. 저장에 성공한 변경은 set 으로, 저장소에서 읽은 것은 add 로 넣는다.
type cache struct {
	mu      sync.RWMutex
	records map[string]model.TokenRecord
	warned  map[string]time.Time
}

func (c *cache) get(token string) (model.TokenRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	r, ok := c.records[token]
	return r, ok
}

func (c *cache) set(r model.TokenRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records[r.Token] = r
}

// add 는 없을 때만 넣고, 캐시에 있게 된 값을 돌려준다.
func (c *cache) add(r model.TokenRecord) model.TokenRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.records[r.Token]; ok {
		return cur
	}
	c.records[r.Token] = r
	return r
}

func (c *cache) shouldWarn(token string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last, ok := c.warned[token]; ok && now.Sub(last) < warnInterval {
		return false
	}
	c.warned[token] = now
	return true
}

// drop 은 원래 만료시각이 olderThan 이전인 Token 과 지난 경고 기록을 뺀다.
func (c *cache) drop(olderThan, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for token, r := range c.records {
		if !r.OrigExpiresAt.After(olderThan) {
			delete(c.records, token)
		}
	}
	for token, last := range c.warned {
		if now.Sub(last) >= warnInterval {
			delete(c.warned, token)
		}
	}
}
