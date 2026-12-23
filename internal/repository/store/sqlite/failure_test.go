package sqlite

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/rcnd-labs/rcnd-go/dbs"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

const envCrashDB = "LIPOT_TEST_CRASH_DB"

func crashEntry(key string, ttl time.Duration, now time.Time) model.CreateRequest {
	return model.CreateRequest{ServiceID: "svc", Key: key, Value: []byte("value-" + key), TTL: ttl, MaxEntries: 1 << 20, Now: now}
}

// TestCrashWriter 는 강제 종료될 하위 프로세스이다. 저장이 끝났다고 답을 받은 키를 한 줄씩 알린다.
func TestCrashWriter(t *testing.T) {
	path := os.Getenv(envCrashDB)
	if path == "" {
		t.Skip("TestKilledProcess 가 하위 프로세스로 실행한다")
	}
	s := open(t, path)
	now := time.Now()
	if _, err := s.Create(t.Context(), crashEntry("expires", time.Millisecond, now)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := 0; ; i++ {
				key := fmt.Sprintf("w%d-%06d", w, i)
				if _, err := s.Create(context.Background(), crashEntry(key, time.Hour, now)); err != nil {
					return
				}
				mu.Lock()
				fmt.Println("saved", key)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
}

// 쓰는 도중 프로세스가 죽어도(SIGKILL) 저장했다고 답한 항목은 남고 DB 는 온전하다. (NFR-R1, R2)
func TestKilledProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lipot.db")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashWriter$")
	cmd.Env = append(os.Environ(), envCrashDB+"="+path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var saved []string
	lines := bufio.NewScanner(out)
	for len(saved) < 500 && lines.Scan() {
		var key string
		if _, err := fmt.Sscanf(lines.Text(), "saved %s", &key); err == nil {
			saved = append(saved, key)
		}
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if len(saved) < 500 {
		t.Fatalf("저장한 수가 적다: %d", len(saved))
	}

	s := open(t, path)
	defer func() { _ = s.Close() }()
	now := time.Now()
	for _, key := range saved {
		e, err := s.Get(t.Context(), "svc", key, now)
		if err != nil || string(e.Value) != "value-"+key {
			t.Fatalf("저장했다고 답한 %s: %v", key, err)
		}
	}
	if _, err := s.Get(t.Context(), "svc", "expires", now); !errors.Is(err, model.ErrEntryNotFound) {
		t.Errorf("만료된 항목: %v", err)
	}
	check, err := dbs.SelectOne[string](t.Context(), s.db.r, "PRAGMA integrity_check", nil)
	if err != nil || check != "ok" {
		t.Errorf("무결성: %q %v", check, err)
	}
	// 항목 수는 저장된 행과 같아야 한다.
	rows, err := dbs.SelectOne[int](t.Context(), s.db.r, "SELECT count(*) FROM entry_meta", nil)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := s.Stats(t.Context())
	if err != nil || stats.Entries["svc"] != rows || rows < len(saved) {
		t.Errorf("항목 수: stats %d, 행 %d, %v", stats.Entries["svc"], rows, err)
	}
}

func unavailable(t *testing.T, what string, err error) {
	t.Helper()
	if model.CodeOf(err) != model.CodeStoreUnavailable {
		t.Errorf("%s: %v, want STORE_UNAVAILABLE", what, err)
	}
}

// 저장 공간이 없으면 쓰기는 STORE_UNAVAILABLE 이고, 읽기와 앞서 저장한 항목은 그대로이다.
func TestDiskFull(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "lipot.db"))
	defer func() { _ = s.Close() }()
	now := time.Now()
	if _, err := s.Create(t.Context(), crashEntry("before", time.Hour, now)); err != nil {
		t.Fatal(err)
	}
	pages, err := dbs.SelectOne[int](t.Context(), s.db.w, "PRAGMA page_count", nil)
	if err != nil {
		t.Fatal(err)
	}
	limit := func(n int) {
		t.Helper()
		if _, err := dbs.Exec(t.Context(), s.db.w, "PRAGMA max_page_count = "+strconv.Itoa(n), nil); err != nil {
			t.Fatal(err)
		}
	}
	limit(pages)
	big := crashEntry("big", time.Hour, now)
	big.Value = make([]byte, 1<<20)
	_, err = s.Create(t.Context(), big)
	unavailable(t, "가득 참", err)
	if e, err := s.Get(t.Context(), "svc", "before", now); err != nil || string(e.Value) != "value-before" {
		t.Errorf("앞서 저장한 항목: %v", err)
	}
	limit(1 << 20)
	if _, err := s.Create(t.Context(), big); err != nil {
		t.Errorf("공간이 생긴 뒤: %v", err)
	}
}

// 다른 프로세스가 쓰기 잠금을 오래 쥐면 쓰기는 STORE_UNAVAILABLE 이고 읽기는 계속된다.
func TestLockedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lipot.db")
	s := open(t, path)
	defer func() { _ = s.Close() }()
	now := time.Now()
	if _, err := s.Create(t.Context(), crashEntry("before", time.Hour, now)); err != nil {
		t.Fatal(err)
	}
	other, err := dbs.Open(dbs.Config{Type: "sqlite", DSN: "file:" + path + "?_txlock=immediate"}, dbs.WithPool(1, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()

	err = dbs.RunTx(t.Context(), other, func(context.Context) error {
		_, err := s.Create(t.Context(), crashEntry("locked", time.Hour, now)) // busy_timeout 5초 뒤 실패한다
		unavailable(t, "잠김", err)
		if _, err := s.Get(t.Context(), "svc", "before", now); err != nil {
			t.Errorf("잠긴 동안의 조회: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(t.Context(), crashEntry("locked", time.Hour, now)); err != nil {
		t.Errorf("잠금이 풀린 뒤: %v", err)
	}
}
