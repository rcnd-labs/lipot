// Package sqlite 는 store 인터페이스의 SQLite 구현이다. SQL 은 이 패키지에만 둔다.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/rcnd-labs/rcnd-go/dbs"
	driver "modernc.org/sqlite" // SQLite 드라이버 (cgo 없음)
	lib "modernc.org/sqlite/lib"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

// 커넥션 풀마다 준비해 두고 재사용하는 쿼리의 상한. 목록 조회는 조건에 따라 SQL 이 달라진다.
const stmtCacheSize = 64

//go:embed migrations
var migrationRoot embed.FS

// migrationsFor 는 저장소 하나의 마이그레이션 파일이다.
func migrationsFor(name string) fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations/"+name)
	if err != nil {
		panic(err) // 이름이 고정 값이라 일어나지 않는다
	}
	return sub
}

// minReadConns 는 읽기 커넥션 수 기본값의 하한이다. 디스크를 기다리는 커넥션은 CPU 를 쓰지 않으므로
// CPU 가 적어도 여러 읽기를 동시에 진행한다.
const minReadConns = 8

// Tuning 은 읽기 커넥션의 조정값이다. 0 이면 기본 동작이다.
type Tuning struct {
	ReadConns  int // 읽기 커넥션 수 (0 은 CPU 수와 minReadConns 중 큰 값)
	CacheBytes int // 커넥션 하나의 PRAGMA cache_size
}

// readers 는 읽기 커넥션 수와 읽기 커넥션에 더할 DSN 이다.
func (t Tuning) readers() (conns int, dsn string) {
	conns, dsn = t.ReadConns, "&_pragma=query_only(1)"
	if conns <= 0 {
		conns = max(minReadConns, runtime.NumCPU())
	}
	if t.CacheBytes > 0 { // 음수는 KiB 단위이다.
		dsn += "&_pragma=cache_size(-" + strconv.Itoa(max(1, t.CacheBytes/1024)) + ")"
	}
	return conns, dsn
}

// pools 는 DB 파일 하나의 쓰기 커넥션(1개)과 읽기 커넥션 풀이다.
type pools struct{ w, r *dbs.DB }

// openPools 는 DB 파일을 열고 스키마를 최신으로 맞춘다. 파일과 디렉토리는 소유자만 읽을 수 있게 만든다.
func openPools(ctx context.Context, path string, migrations fs.FS, tuning Tuning) (p pools, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return p, fmt.Errorf("sqlite: create directory: %w", err)
	}
	// WAL·SHM 파일은 DB 파일의 권한을 따른다.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return p, fmt.Errorf("sqlite: create file: %w", err)
	}
	if err := f.Close(); err != nil {
		return p, fmt.Errorf("sqlite: create file: %w", err)
	}

	esc := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	dsn := "file:" + esc + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(wal)" +
		"&_pragma=synchronous(full)&_pragma=fullfsync(1)&_pragma=temp_store(memory)"
	// 쓰기 트랜잭션은 시작할 때 쓰기 잠금을 얻는다(immediate).
	if p.w, err = connect(dsn+"&_txlock=immediate", 1); err != nil {
		return p, err
	}
	defer func() {
		if err != nil {
			_ = p.close()
		}
	}()
	if err = migrate(ctx, p.w, migrations); err != nil {
		return p, err
	}
	conns, readDSN := tuning.readers()
	p.r, err = connect(dsn+readDSN, conns)
	return p, err
}

// connect 는 커넥션 수를 고정한 연결을 연다. 커넥션은 다시 만들지 않는다.
func connect(dsn string, conns int) (*dbs.DB, error) {
	// 정상 쿼리의 Debug 로그는 요청 로그를 덮으므로 끈다. 실패와 느린 쿼리 로그는 남는다.
	db, err := dbs.Open(dbs.Config{Type: "sqlite", DSN: dsn}, dbs.WithPool(conns, conns, 0),
		dbs.WithStmtCache(stmtCacheSize), dbs.WithQueryDebugLog(false))
	if err != nil {
		return nil, fmt.Errorf("sqlite: open: %w", err)
	}
	return db, nil
}

func (p pools) close() error {
	var errs []error
	for _, db := range []*dbs.DB{p.r, p.w} {
		if db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

type versionRow struct {
	UserVersion int `db:"user_version"`
}

// migrate 는 PRAGMA user_version 보다 큰 번호의 파일을 차례로 적용한다.
// DB 의 번호가 실행 파일이 아는 것보다 높으면 오류이다.
func migrate(ctx context.Context, db *dbs.DB, files fs.FS) error {
	names, err := fs.Glob(files, "*.sql") // 이름 순
	if err != nil || len(names) == 0 {
		return fmt.Errorf("sqlite: no migrations: %w", err)
	}
	row, err := dbs.SelectOne[versionRow](ctx, db, "PRAGMA user_version", nil)
	if err != nil {
		return fmt.Errorf("sqlite: read schema version: %w", err)
	}
	current, latest := row.UserVersion, 0
	for _, name := range names {
		num, _, _ := strings.Cut(filepath.Base(name), "_")
		version, err := strconv.Atoi(num)
		if err != nil || version <= latest {
			return fmt.Errorf("sqlite: bad migration file name %q", name)
		}
		latest = version
		if version <= current {
			continue
		}
		script, err := fs.ReadFile(files, name)
		if err != nil {
			return fmt.Errorf("sqlite: read migration %s: %w", name, err)
		}
		err = dbs.RunTx(ctx, db, func(ctx context.Context) error {
			if _, err := dbs.Exec(ctx, db, string(script), nil); err != nil {
				return err
			}
			_, err := dbs.Exec(ctx, db, "PRAGMA user_version = "+strconv.Itoa(version), nil)
			return err
		})
		if err != nil {
			return fmt.Errorf("sqlite: apply migration %s: %w", name, err)
		}
	}
	if current > latest {
		return fmt.Errorf("sqlite: db schema version %d is newer than this binary knows (%d)", current, latest)
	}
	return nil
}

// storeError 는 드라이버 오류를 저장소 오류로 바꾼다. 코드가 있는 오류는 그대로 둔다.
func storeError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*model.Error](err); ok {
		return err
	}
	if e, ok := errors.AsType[*driver.Error](err); ok {
		switch e.Code() & 0xff {
		case lib.SQLITE_BUSY, lib.SQLITE_LOCKED, lib.SQLITE_IOERR, lib.SQLITE_FULL,
			lib.SQLITE_CANTOPEN, lib.SQLITE_READONLY, lib.SQLITE_CORRUPT, lib.SQLITE_NOTADB:
			return model.Wrap(model.CodeStoreUnavailable, "store unavailable", err)
		}
	}
	if errors.Is(err, sql.ErrConnDone) || strings.Contains(err.Error(), "database is closed") {
		return model.Wrap(model.CodeStoreUnavailable, "store unavailable", err)
	}
	return model.Wrap(model.CodeInternal, "internal error", err)
}
