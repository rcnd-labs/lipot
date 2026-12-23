package sqlite

import (
	"context"
	"errors"
	"sync"

	"github.com/rcnd-labs/rcnd-go/dbs"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// maxBatch 는 한 트랜잭션에 모으는 쓰기의 최대 건수이다.
const maxBatch = 256

var errClosed = model.NewError(model.CodeStoreUnavailable, "store is closed")

// job 은 writer 에 맡기는 쓰기 하나이다. err 는 done 이 닫힌 뒤에 읽는다.
type job struct {
	ctx  context.Context
	run  func(context.Context) error // ctx 는 묶음의 트랜잭션을 싣는다
	err  error
	done chan struct{}
}

// writer 는 대기 중인 쓰기를 모아 한 트랜잭션으로 커밋한다(그룹 커밋).
// 요청을 더 모으려고 기다리지 않는다. 커밋이 끝난 뒤에 각 요청에 응답한다.
type writer struct {
	db    *dbs.DB
	queue chan *job
	mu    sync.RWMutex // closed 와 queue 닫기를 보호한다
	shut  bool
	ended chan struct{}
	// onBatch 는 커밋한 묶음의 건수를 받는다. (테스트용)
	onBatch func(n int)
}

func newWriter(db *dbs.DB) *writer {
	w := &writer{db: db, queue: make(chan *job, maxBatch), ended: make(chan struct{})}
	go w.loop()
	return w
}

// do 는 run 을 쓰기 트랜잭션 안에서 실행하고 커밋까지 기다린다.
// run 이 실패하면 그 run 의 변경만 되돌린다. 실행 전에 ctx 가 취소되면 실행하지 않는다.
func (w *writer) do(ctx context.Context, run func(context.Context) error) error {
	j := &job{ctx: ctx, run: run, done: make(chan struct{})}
	if err := w.enqueue(j); err != nil {
		return err
	}
	// 대기열에 넣은 뒤에는 결과를 기다린다. 커밋될 수 있는 요청을 취소로 답하지 않기 위함이다.
	<-j.done
	return j.err
}

func (w *writer) enqueue(j *job) error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.shut {
		return errClosed
	}
	select {
	case w.queue <- j:
		return nil
	case <-j.ctx.Done():
		return j.ctx.Err()
	}
}

// close 는 대기 중인 요청을 처리한 뒤 writer 를 끝낸다.
func (w *writer) close() {
	w.mu.Lock()
	if !w.shut {
		w.shut = true
		close(w.queue)
	}
	w.mu.Unlock()
	<-w.ended
}

func (w *writer) loop() {
	defer close(w.ended)
	batch := make([]*job, 0, maxBatch)
	for first := range w.queue {
		batch = append(batch[:0], first)
	collect:
		for len(batch) < maxBatch {
			select {
			case j, ok := <-w.queue:
				if !ok {
					break collect
				}
				batch = append(batch, j)
			default:
				break collect
			}
		}
		w.commit(batch)
	}
}

func (w *writer) commit(batch []*job) {
	err := w.run(batch)
	for _, j := range batch {
		if err != nil {
			j.err = err // 커밋하지 못하면 묶음 전체가 실패다.
		}
		close(j.done)
	}
	if err == nil && w.onBatch != nil {
		w.onBatch(len(batch))
	}
}

// run 은 요청마다 SAVEPOINT 를 두고 실행한다. 요청의 오류는 job 에 담고, 트랜잭션의 오류는 돌려준다.
// 트랜잭션은 요청의 ctx 를 쓰지 않는다. 한 요청의 취소가 묶음 전체를 중단하지 않게 함이다.
func (w *writer) run(batch []*job) error {
	return dbs.RunTx(context.Background(), w.db, func(ctx context.Context) error {
		for _, j := range batch {
			if j.err = j.ctx.Err(); j.err != nil {
				continue
			}
			if err := w.exec(ctx, "SAVEPOINT job"); err != nil {
				return err
			}
			if j.err = j.run(ctx); j.err != nil {
				if err := w.exec(ctx, "ROLLBACK TO job"); err != nil {
					return errors.Join(j.err, err)
				}
			}
			if err := w.exec(ctx, "RELEASE job"); err != nil {
				return errors.Join(j.err, err)
			}
		}
		return nil
	})
}

func (w *writer) exec(ctx context.Context, query string) error {
	_, err := dbs.Exec(ctx, w.db, query, nil)
	return err
}
