// Package runner 는 서버의 생명주기와 의존성 조립을 맡는다.
package runner

import (
	"context"
	"fmt"

	"github.com/rcnd-labs/rcnd-go/apps"
	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/base/config"
	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/service/settings"
)

// Runner 는 lipot 서버이다.
type Runner struct {
	Settings *settings.Manager
}

func New() *Runner { return &Runner{} }

// Options 는 서버에 필요한 apps 옵션이다.
func Options() []apps.AppOption {
	return []apps.AppOption{
		apps.WithRunAs(apps.RunAsServer),
		// 설정(console_log, log_base_path 등)대로 로거를 만든다.
		apps.WithLoggerInitializer(apps.DefaultLoggerInitializer()),
	}
}

// Prepare 는 설정을 읽고 검증한다. 실패하면 기동을 중단한다.
func (r *Runner) Prepare(ctx context.Context, _ *apps.BaseAppConf) error {
	first, err := config.Load(config.Apps())
	if err != nil {
		return apps.NewExitError(apps.ExitCodeFail, fmt.Errorf("설정: %w", err))
	}
	r.Settings = settings.New(first, reload)
	report(ctx, "설정을 읽었다", first)
	return nil
}

// reload 는 설정 파일을 다시 읽어 검증한다.
func reload() (*model.Snapshot, error) {
	if err := apps.ReloadConf(); err != nil {
		return nil, err
	}
	return config.Load(config.Apps())
}

func report(ctx context.Context, message string, s *model.Snapshot) {
	logs.InfoContext(ctx, message, logs.Any("services", len(s.Services)), logs.Any("listen", s.Server.Listen), logs.Any("admin_listen", s.Server.AdminListen))
	for _, w := range s.Warnings {
		logs.WarnContext(ctx, w)
	}
}

// Run 은 서버를 시작한다. HTTP 서버와 저장소는 아직 없다.
func (r *Runner) Run(context.Context) error { return nil }

// Finalize 는 자원을 정리한다.
func (r *Runner) Finalize(ctx context.Context) { logs.InfoContext(ctx, "종료한다") }
