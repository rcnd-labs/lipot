// Package config 는 설정 값을 읽어 검증한 model.Snapshot 을 만든다.
// 설정 파일은 rcnd-go 의 apps 가 읽으며 이 패키지는 파일을 직접 파싱하지 않는다.
package config

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/rcnd-labs/rcnd-go/apps"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// 기본값.
const (
	DefaultAdminListen   = "127.0.0.1:8081"
	DefaultMaxValueBytes = 1 << 20
	DefaultPurgeInterval = time.Minute
	DefaultTokenTTL      = 24 * time.Hour
	DefaultReplacedGrace = time.Minute
	DefaultTTL           = 24 * time.Hour
	DefaultMaxTTL        = 720 * time.Hour
	DefaultMaxApps       = 50
	DefaultMaxEntries    = 100000

	storeTypeSQLite = "sqlite"

	DefaultReadCacheTTL   = 30 * time.Minute
	DefaultReadCacheBytes = 64 << 20
)

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

	serviceKeys = []string{"id", "api_keys", "default_ttl", "max_ttl", "sliding_ttl", "max_value_bytes", "max_apps", "max_entries", "allow_no_expiry"}
	apiKeyKeys  = []string{"key_id", "key", "enabled"}
)

// Source 는 합쳐진 설정을 읽는 함수이다. (테스트에서 바꾼다)
type Source struct {
	Str  func(key string) string
	Map  func(key string) map[string]any
	Maps func(key string) []map[string]any
}

// Apps 는 apps 가 읽어 둔 설정이다.
func Apps() Source {
	return Source{
		Str:  apps.GetConfStrVal,
		Map:  apps.GetConfMap,
		Maps: apps.GetConfMaps,
	}
}

// loader 는 오류를 모아 한 번에 알린다.
type loader struct {
	src  Source
	errs []error
}

func (l *loader) fail(format string, a ...any) {
	l.errs = append(l.errs, fmt.Errorf(format, a...))
}

// Load 는 설정을 읽고 검증한다. 오류는 모두 모아 돌려준다. 오류 문구에 Key 원문을 넣지 않는다.
func Load(src Source) (*model.Snapshot, error) {
	l := &loader{src: src}
	for _, key := range []string{"app_id", "stage", "server.listen"} {
		if src.Str(key) == "" {
			l.fail("%s 가 필요하다", key)
		}
	}
	// 영역 전체가 문자열로 덮이면(같은 이름의 환경변수 등) 내용이 조용히 사라지므로 거부한다.
	for _, key := range []string{"server", "store", "read_cache", "limits", "purge", "auth", "service_defaults", "admin", "services"} {
		if src.Str(key) != "" {
			l.fail("%s 는 값 하나가 아니라 설정 영역이어야 한다 (같은 이름의 환경변수가 있는지 확인한다)", key)
		}
	}

	s := &model.Snapshot{
		Server: model.ServerSettings{
			Listen:      src.Str("server.listen"),
			AdminListen: l.str("server.admin_listen", DefaultAdminListen),
		},
		Store: model.StoreSettings{Entry: l.tuned("store.entry"), Token: l.backend("store.token")},
		ReadCache: model.ReadCacheSettings{
			Enabled:  l.boolean("read_cache.enabled", src.Str("read_cache.enabled"), false),
			TTL:      l.duration("read_cache.ttl", src.Str("read_cache.ttl"), DefaultReadCacheTTL),
			MaxBytes: l.positive("read_cache.max_bytes", src.Str("read_cache.max_bytes"), DefaultReadCacheBytes),
		},
		MaxValueBytes: l.positive("limits.max_value_bytes", src.Str("limits.max_value_bytes"), DefaultMaxValueBytes),
		PurgeInterval: l.duration("purge.interval", src.Str("purge.interval"), DefaultPurgeInterval),
		TokenTTL:      l.duration("auth.token_ttl", src.Str("auth.token_ttl"), DefaultTokenTTL),
		ReplacedGrace: l.duration("auth.replaced_token_grace", src.Str("auth.replaced_token_grace"), DefaultReplacedGrace),
		Services:      map[string]*model.Service{},
		KeyIndex:      map[string]model.ServiceKey{},
	}
	if s.Store.Entry.Path != "" && s.Store.Entry.Path == s.Store.Token.Path {
		l.fail("store.entry 와 store.token 은 서로 다른 파일이어야 한다")
	}
	if s.ReplacedGrace >= s.TokenTTL {
		l.fail("auth.replaced_token_grace 는 auth.token_ttl 보다 짧아야 한다")
	}

	secrets := map[string]string{} // Key 원문 → key_id
	ids := map[string]bool{}
	register := func(where string, keys []model.APIKey, serviceID string) {
		for _, k := range keys {
			if ids[k.ID] {
				l.fail("%s: key_id %q 가 중복이다", where, k.ID)
				continue
			}
			ids[k.ID] = true
			if other, ok := secrets[k.Secret]; ok {
				l.fail("%s: key_id %q 와 %q 의 Key 원문이 같다", where, k.ID, other)
				continue
			}
			secrets[k.Secret] = k.ID
			sk := model.ServiceKey{Key: k, ServiceID: serviceID}
			s.KeyIndex[k.ID] = sk
			if serviceID != "" {
				s.ServiceKeys = append(s.ServiceKeys, sk)
			}
		}
	}

	s.AdminKeys = l.apiKeys("admin.api_keys", src.Map("admin")["api_keys"])
	register("admin", s.AdminKeys, "")

	defTTL := l.duration("service_defaults.default_ttl", src.Str("service_defaults.default_ttl"), DefaultTTL)
	maxTTL := l.duration("service_defaults.max_ttl", src.Str("service_defaults.max_ttl"), DefaultMaxTTL)

	raw := src.Maps("services")
	for i, m := range raw {
		svc := l.service(fmt.Sprintf("services[%d]", i), m, s.MaxValueBytes, defTTL, maxTTL)
		if svc == nil {
			continue
		}
		if _, dup := s.Services[svc.ID]; dup {
			l.fail("서비스 ID %q 가 중복이다", svc.ID)
			continue
		}
		s.Services[svc.ID] = svc
		register("services["+svc.ID+"]", svc.Keys, svc.ID)
	}

	if len(s.AdminKeys) == 0 {
		s.Warnings = append(s.Warnings, "admin.api_keys 가 없어 admin API 를 쓸 수 없다")
	}
	if len(s.Services) == 0 {
		s.Warnings = append(s.Warnings, "등록한 서비스가 없다")
	}
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return s, nil
}

func (l *loader) str(key, def string) string {
	if v := l.src.Str(key); v != "" {
		return v
	}
	return def
}

// 읽기 커넥션 수의 상한. 커넥션마다 메모리를 쓴다.
const maxReadConns = 256

// tuned 는 backend 에 sqlite 읽기 커넥션의 조정값을 더해 읽는다.
func (l *loader) tuned(prefix string) model.Backend {
	b := l.backend(prefix)
	number := func(key string) int {
		name := prefix + ".sqlite." + key
		v := l.src.Str(name)
		if v == "0" { // 기본 동작을 적어 둔 것
			return 0
		}
		return l.positive(name, v, 0)
	}
	b.ReadConns, b.CacheBytes = number("read_conns"), number("cache_bytes")
	if b.ReadConns > maxReadConns {
		l.fail("%s.sqlite.read_conns 는 %d 이하여야 한다", prefix, maxReadConns)
	}
	return b
}

func (l *loader) backend(prefix string) model.Backend {
	b := model.Backend{Type: l.src.Str(prefix + ".type")}
	switch b.Type {
	case "":
		l.fail("%s.type 이 필요하다", prefix)
	case storeTypeSQLite:
		if b.Path = l.src.Str(prefix + ".sqlite.path"); b.Path == "" {
			l.fail("%s.sqlite.path 가 필요하다", prefix)
		}
	default:
		l.fail("%s.type %q 는 지원하지 않는다", prefix, b.Type)
	}
	return b
}

func (l *loader) duration(name, v string, def time.Duration) time.Duration {
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d%time.Second != 0 {
		l.fail("%s: %q 는 1초 단위의 양수 기간이어야 한다", name, v)
		return def
	}
	return d
}

func (l *loader) positive(name, v string, def int) int {
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		l.fail("%s: %q 는 양의 정수여야 한다", name, v)
		return def
	}
	return n
}

func (l *loader) boolean(name, v string, def bool) bool {
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.fail("%s: %q 는 true 또는 false 여야 한다", name, v)
		return def
	}
	return b
}

// scalar 는 설정 값 하나를 문자열로 바꾼다. 없으면 빈 문자열이다.
func (l *loader) scalar(name string, v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool, int, int64, uint64, float64:
		return fmt.Sprint(t)
	}
	l.fail("%s 는 값 하나여야 한다", name)
	return ""
}

// unknown 은 모르는 항목을 거부한다. 오타가 조용히 기본값이 되는 것을 막는다.
func (l *loader) unknown(where string, m map[string]any, known []string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(known, strings.ToLower(k)) {
			l.fail("%s: 알 수 없는 항목 %q", where, k)
		}
	}
}

func (l *loader) apiKeys(where string, v any) []model.APIKey {
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		l.fail("%s 는 목록이어야 한다", where)
		return nil
	}
	var keys []model.APIKey
	for i, item := range list {
		at := fmt.Sprintf("%s[%d]", where, i)
		m, ok := item.(map[string]any)
		if !ok {
			l.fail("%s 는 key_id, key, enabled 를 가진 항목이어야 한다", at)
			continue
		}
		l.unknown(at, m, apiKeyKeys)
		id, _ := m["key_id"].(string)
		secret, _ := m["key"].(string)
		if !namePattern.MatchString(id) {
			l.fail("%s: key_id 는 영문·숫자·. _ - 1~64자여야 한다", at)
			continue
		}
		if secret == "" {
			l.fail("%s: key 는 비어 있지 않은 문자열이어야 한다", at)
			continue
		}
		enabled := l.boolean(at+".enabled", l.scalar(at+".enabled", m["enabled"]), true)
		keys = append(keys, model.APIKey{ID: id, Secret: secret, Enabled: enabled})
	}
	return keys
}

func (l *loader) service(where string, m map[string]any, limit int, defTTL, maxTTL time.Duration) *model.Service {
	l.unknown(where, m, serviceKeys)
	id := l.scalar(where+".id", m["id"])
	if !namePattern.MatchString(id) {
		l.fail("%s: id 는 영문·숫자·. _ - 1~64자여야 한다", where)
		return nil
	}
	where = "services[" + id + "]"
	get := func(key string) (string, string) {
		name := where + "." + key
		return name, l.scalar(name, m[key])
	}
	dur := func(key string, def time.Duration) time.Duration {
		name, v := get(key)
		return l.duration(name, v, def)
	}
	num := func(key string, def int) int {
		name, v := get(key)
		return l.positive(name, v, def)
	}
	flag := func(key string) bool {
		name, v := get(key)
		return l.boolean(name, v, false)
	}
	svc := &model.Service{
		ID:            id,
		Keys:          l.apiKeys(where+".api_keys", m["api_keys"]),
		DefaultTTL:    dur("default_ttl", defTTL),
		MaxTTL:        dur("max_ttl", maxTTL),
		SlidingTTL:    flag("sliding_ttl"),
		MaxValueBytes: num("max_value_bytes", limit),
		MaxApps:       num("max_apps", DefaultMaxApps),
		MaxEntries:    num("max_entries", DefaultMaxEntries),
		AllowNoExpiry: flag("allow_no_expiry"),
	}
	if len(svc.Keys) == 0 {
		l.fail("%s: api_keys 가 필요하다", where)
	}
	if svc.DefaultTTL > svc.MaxTTL {
		l.fail("%s: default_ttl 은 max_ttl 이하여야 한다", where)
	}
	if svc.MaxValueBytes > limit {
		l.fail("%s: max_value_bytes 는 limits.max_value_bytes(%d) 이하여야 한다", where, limit)
	}
	return svc
}
