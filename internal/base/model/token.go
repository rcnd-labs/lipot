package model

import (
	"log/slog"
	"time"
)

// TokenKind 는 Token 의 범위이다.
type TokenKind string

const (
	TokenService TokenKind = "service"
	TokenAdmin   TokenKind = "admin"
)

// TokenStatus 는 저장된 상태이다. 만료 여부는 시각으로 판정한다.
type TokenStatus string

const (
	TokenActive   TokenStatus = "active"
	TokenReplaced TokenStatus = "replaced"
	TokenRevoked  TokenStatus = "revoked"
)

// TokenRecord 는 발급한 Token 하나이다. Token 원문을 담으므로 그대로 로그에 남기지 않는다.
type TokenRecord struct {
	Token         string
	Kind          TokenKind
	ServiceID     string // admin 은 빈 값
	AppID         string
	InstanceID    string
	KeyID         string
	Status        TokenStatus
	IssuedAt      time.Time
	ExpiresAt     time.Time // 현재 유효 한도 (replaced 는 단축된 값)
	OrigExpiresAt time.Time // 발급 때의 만료시각
	ReplacedAt    time.Time
}

// IssueRequest 는 Token 발급 요청이다.
type IssueRequest struct {
	Record        TokenRecord
	MaxApps       int           // service Token 의 새 App ID 에만 적용한다
	ReplacedGrace time.Duration // 다른 인스턴스가 로그인했을 때 기존 Token 의 남은 시간
	Now           time.Time
}

// IssueResult 는 발급 결과이다. Replaced 는 이번 발급으로 교체·폐기된 이전 Token 이다.
type IssueResult struct {
	Issued   TokenRecord
	Replaced []TokenRecord
}

// Token 원문은 출력하지 않는다.
func (r TokenRecord) String() string {
	return "Token(" + string(r.Kind) + "/" + r.ServiceID + "/" + r.AppID + ")"
}

// GoString 은 %#v 출력에도 원문이 나오지 않게 한다.
func (r TokenRecord) GoString() string { return r.String() }

func (r TokenRecord) LogValue() slog.Value { return slog.StringValue(r.String()) }

// Principal 은 인증된 호출 주체이다.
type Principal struct {
	Kind       TokenKind
	ServiceID  string // admin 은 빈 값
	AppID      string
	InstanceID string
	KeyID      string
	Token      string // 폐기할 때 쓴다. 출력하지 않는다
}

func (p Principal) Actor() Actor { return Actor{AppID: p.AppID, InstanceID: p.InstanceID} }

func (p Principal) String() string {
	return "Principal(" + string(p.Kind) + "/" + p.ServiceID + "/" + p.AppID + ")"
}

func (p Principal) GoString() string { return p.String() }

func (p Principal) LogValue() slog.Value { return slog.StringValue(p.String()) }
