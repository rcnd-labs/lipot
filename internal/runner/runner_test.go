package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rcnd-labs/rcnd-go/apps"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// 실제 설정 파일을 apps 로 읽어 기동 → 재로딩 → 잘못된 재로딩을 확인한다. (apps 는 프로세스에 하나라 한 번만 띄운다)
func TestSettingsWithApps(t *testing.T) {
	dir := t.TempDir()
	example, err := os.ReadFile("../../lipot.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app.yaml")
	write := func(content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Error(err)
		}
	}
	// 인증이 없는 동안은 루프백만 열 수 있다. DB 는 임시 디렉토리에 만든다.
	text := strings.NewReplacer(`listen: ":8080"`, `listen: "127.0.0.1:0"`, "./data/", dir+"/data/").Replace(string(example))
	example = []byte(text)
	write(text)

	r := New()
	ran := false
	body := func(context.Context) error {
		ran = true
		s := r.Settings.Current()
		order, auth := s.Services["svc-order"], s.Services["svc-auth"]
		if order == nil || auth == nil {
			t.Fatalf("예시의 서비스: %v", s.Services)
		}
		if !order.SlidingTTL || order.MaxValueBytes != 65536 || auth.MaxEntries != 100000 || len(order.Keys) != 1 {
			t.Errorf("예시의 값: %+v %+v", order, auth)
		}

		write(strings.Replace(string(example), "id: svc-auth", "id: svc-login", 1))
		if _, err := r.Settings.Reload(); err != nil {
			t.Fatal(err)
		}
		if s = r.Settings.Current(); s.Services["svc-login"] == nil || s.Services["svc-auth"] != nil {
			t.Errorf("재로딩한 서비스: %v", s.Services)
		}

		write(strings.Replace(string(example), "max_ttl: 1h", "max_ttl: 1s", 1))
		if _, err := r.Settings.Reload(); model.CodeOf(err) != model.CodeConfigInvalid {
			t.Errorf("잘못된 설정: %v", err)
		}
		if r.Settings.Current() != s {
			t.Error("실패하면 기존 설정을 유지한다")
		}
		return nil
	}
	code, err := apps.CreateAndRun("lipot-test", body,
		apps.WithPreparer(r.Prepare),
		apps.WithArgs([]string{"--configPath", dir, "--logBasePath", filepath.Join(dir, "logs"), "--consoleLog=false"}),
	)
	if r.entries != nil {
		_ = r.entries.Close()
	}
	if r.tokens != nil {
		_ = r.tokens.Close()
	}
	if err != nil || code != 0 || !ran {
		t.Fatalf("code=%d ran=%v err=%v", code, ran, err)
	}
}
