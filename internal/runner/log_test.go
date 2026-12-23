package runner

import (
	"bytes"
	"sync"
	"testing"

	"github.com/rcnd-labs/rcnd-go/logs"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLogs 는 테스트 동안 기본 로거를 to 에 쓰게 한다.
func captureLogs(t *testing.T, to *syncBuffer) {
	t.Helper()
	previous := logs.Default()
	logs.SetDefault(logs.NewLogger(to, logs.WithConsoleFlag(false)))
	t.Cleanup(func() { logs.SetDefault(previous) })
}
