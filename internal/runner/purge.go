package runner

import (
	"context"
	"errors"

	"github.com/rcnd-labs/rcnd-go/clocks"
	"github.com/rcnd-labs/rcnd-go/logs"

	"github.com/rcnd-labs/lipot/internal/server/admin"
	"github.com/rcnd-labs/lipot/internal/service/entries"
)

// purge 는 만료 정리를 한 번 실행한다. 주기 작업과 admin 요청이 겹치지 않게 하나씩 실행한다.
// 항목 정리가 실패해도 Token 정리는 한다.
func (r *Runner) purge(ctx context.Context, clk clocks.Clock, removedServices bool) (admin.PurgeCounts, error) {
	r.purging.Lock()
	defer r.purging.Unlock()

	now := clk.Now()
	res, entryErr := entries.New(r.entries, r.Settings).Purge(ctx, entries.PurgeOptions{Now: now, RemovedServices: removedServices})
	tokens, tokenErr := r.auth.PurgeTokens(ctx, now)
	r.metrics.Purged(res.Entries, tokens)
	return admin.PurgeCounts{Entries: res.Entries, Tokens: tokens}, errors.Join(entryErr, tokenErr)
}

// purgeLoop 는 ctx 가 끝날 때까지 purge.interval 마다 정리한다. 작업이 길어지면 겹치지 않고 이어서 한다.
func (r *Runner) purgeLoop(ctx context.Context, clk clocks.Clock) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-clk.After(r.Settings.Current().PurgeInterval): // 재로딩한 주기는 다음 대기부터 적용된다
		}
		counts, err := r.purge(ctx, clk, false)
		if err != nil && ctx.Err() == nil {
			logs.ErrorContext(ctx, "만료 정리 실패", logs.Any("error", err.Error()))
		}
		if counts.Entries+counts.Tokens > 0 {
			logs.InfoContext(ctx, "만료 정리", logs.Any("entries_deleted", counts.Entries), logs.Any("tokens_deleted", counts.Tokens))
		}
	}
}

// startPurge 는 주기 정리를 시작하고, 멈추고 끝나기를 기다리는 함수를 돌려준다.
func (r *Runner) startPurge(ctx context.Context, clk clocks.Clock) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.purgeLoop(ctx, clk)
	}()
	return func() {
		cancel()
		<-done
	}
}
