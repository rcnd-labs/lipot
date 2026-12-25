package model

import (
	"log/slog"
	"time"
)

// Snapshot 은 검증을 마친 설정이다. 만든 뒤에는 바꾸지 않는다.
type Snapshot struct {
	Server        ServerSettings
	Store         StoreSettings
	ReadCache     ReadCacheSettings
	MaxValueBytes int // 서비스가 정할 수 있는 값 크기의 상한
	PurgeInterval time.Duration
	TokenTTL      time.Duration
	ReplacedGrace time.Duration
	AdminKeys     []APIKey
	Services      map[string]*Service

	ServiceKeys []ServiceKey          // 전체 서비스 Key (Token 발급 때 모두 비교한다)
	KeyIndex    map[string]ServiceKey // key_id 로 찾기. admin Key 는 ServiceID 가 빈 값

	Warnings []string
}

// ServerSettings 는 재기동해야 바뀌는 항목이다.
type ServerSettings struct {
	Listen      string
	AdminListen string
}

// StoreSettings 는 재기동해야 바뀌는 항목이다.
type StoreSettings struct{ Entry, Token Backend }

// ReadCacheSettings 는 키 단건 조회 캐시의 설정이다. 바꾸려면 재시작해야 한다.
type ReadCacheSettings struct {
	Enabled  bool
	TTL      time.Duration // 캐시에 두는 최대 시간
	MaxBytes int           // 캐시 전체의 크기 상한
}

// CacheStats 는 조회 캐시의 지표이다.
type CacheStats struct {
	Hits, Misses, Evictions uint64
	Bytes                   int64
	Items                   int
}

// Backend 는 저장소 구현의 선택이다.
type Backend struct {
	Type string
	Path string
	// 아래 둘은 sqlite 의 읽기 커넥션 조정값이다. 0 이면 기본 동작이다.
	ReadConns  int // 읽기 커넥션 수 (0 은 기본값)
	CacheBytes int // 커넥션 하나의 페이지 캐시 크기
}

// Service 는 서비스 하나의 설정이다.
type Service struct {
	ID            string
	Keys          []APIKey
	DefaultTTL    time.Duration
	MaxTTL        time.Duration
	SlidingTTL    bool
	MaxValueBytes int
	MaxApps       int
	MaxEntries    int
	AllowNoExpiry bool
}

// APIKey 는 설정에 등록한 Key 이다. 로그와 출력에는 key_id 만 나온다.
type APIKey struct {
	ID      string
	Secret  string
	Enabled bool
}

func (k APIKey) String() string { return "APIKey(" + k.ID + ")" }

// GoString 은 %#v 출력에도 원문이 나오지 않게 한다.
func (k APIKey) GoString() string { return k.String() }

func (k APIKey) LogValue() slog.Value { return slog.StringValue(k.String()) }

// ServiceKey 는 Key 와 그 Key 의 서비스이다.
type ServiceKey struct {
	Key       APIKey
	ServiceID string
}
