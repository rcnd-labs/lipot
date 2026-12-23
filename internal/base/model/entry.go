package model

import "time"

// Actor 는 항목을 만들거나 갱신한 주체이다.
type Actor struct{ AppID, InstanceID string }

// EntryMeta 는 값을 뺀 항목의 정보이다.
type EntryMeta struct {
	ServiceID, Key       string
	Version              int64 // 변경 이력 번호. 생성 1, 갱신마다 +1
	CreatedAt, UpdatedAt time.Time
	ExpiresAt            time.Time     // zero 면 무제한
	TTL                  time.Duration // 적용된 수명 (sliding 연장의 기준값). 0 이면 무제한
	ValueSize            int
	ValueChecksum        uint32 // CRC32C
	Tags                 map[string]string
	CreatedBy, UpdatedBy Actor
}

// Entry 는 항목의 정보와 값이다.
type Entry struct {
	Meta  EntryMeta
	Value []byte
}

// CreateRequest 는 항목 생성 요청이다.
type CreateRequest struct {
	ServiceID, Key string
	Value          []byte
	ValueChecksum  uint32
	Tags           map[string]string
	TTL            time.Duration // 0 이면 무제한
	MaxEntries     int
	CreatedBy      Actor
	Now            time.Time
}

// UpdateRequest 는 항목 갱신 요청이다.
type UpdateRequest struct {
	ServiceID, Key  string
	ExpectedVersion int64
	Value           []byte
	ValueChecksum   uint32
	Tags            *map[string]string // nil 이면 그대로
	ApplyExpiry     bool               // false 면 만료시각과 TTL 을 바꾸지 않는다
	TTL             time.Duration      // ApplyExpiry 일 때 0 이면 저장된 TTL 을 쓴다
	UpdatedBy       Actor
	Now             time.Time
}

// TouchRequest 는 값과 버전을 두고 만료시각만 옮기는 요청이다.
type TouchRequest struct {
	ServiceID, Key string
	TTL            time.Duration // 0 이면 저장된 TTL 을 쓴다
	Now            time.Time
}

// ListRequest 는 목록 조회 요청이다. Prefix 와 Tags 가운데 하나 이상이 있다.
type ListRequest struct {
	ServiceID string
	Prefix    string
	Tags      map[string]string
	After     string // 이 키 다음부터
	Limit     int
	Now       time.Time
}

// ListResult 는 키 순서의 목록이다.
type ListResult struct {
	Entries []EntryMeta
	More    bool // 뒤에 항목이 더 있다
}

// EntryStats 는 저장소의 상태 값이다.
type EntryStats struct {
	Entries map[string]int // 서비스 ID 별 저장 항목 수 (purge 전의 만료 항목 포함)
}
