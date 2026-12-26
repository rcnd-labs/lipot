// Package settings 는 현재 설정(Snapshot)을 보관하고 다시 읽는다.
package settings

import (
	"sync"
	"sync/atomic"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// Loader 는 설정을 새로 읽어 검증한 Snapshot 을 만든다.
type Loader func() (*model.Snapshot, error)

// Manager 는 현재 Snapshot 을 보관한다.
type Manager struct {
	mu      sync.Mutex // 재로딩은 한 번에 하나만 한다 (읽는 도중 설정이 바뀌지 않게 함)
	current atomic.Pointer[model.Snapshot]
	reload  Loader
}

// New 는 기동 때 읽은 first 를 현재 설정으로 둔다.
func New(first *model.Snapshot, reload Loader) *Manager {
	m := &Manager{reload: reload}
	m.current.Store(first)
	return m
}

// Current 는 현재 설정이다. 요청 하나를 처리하는 동안에는 한 번 받은 값을 계속 쓴다.
func (m *Manager) Current() *model.Snapshot { return m.current.Load() }

// Reload 는 설정을 다시 읽어 바꾼다. 실패하면 CONFIG_INVALID 이고 기존 설정을 유지한다.
// 서버, 저장소, 조회 캐시 항목의 변경은 반영하지 않고 경고로 돌려준다.
func (m *Manager) Reload() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	next, err := m.reload()
	if err != nil {
		return nil, model.Wrap(model.CodeConfigInvalid, "configuration is invalid", err)
	}
	old := m.current.Load()
	if next.Server != old.Server {
		next.Server = old.Server
		next.Warnings = append(next.Warnings, "server 항목의 변경은 재기동해야 반영된다")
	}
	if next.Store != old.Store {
		next.Store = old.Store
		next.Warnings = append(next.Warnings, "store 항목의 변경은 재기동해야 반영된다")
	}
	if next.ReadCache != old.ReadCache {
		next.ReadCache = old.ReadCache
		next.Warnings = append(next.Warnings, "read_cache 항목의 변경은 재기동해야 반영된다")
	}
	m.current.Store(next)
	return next.Warnings, nil
}
