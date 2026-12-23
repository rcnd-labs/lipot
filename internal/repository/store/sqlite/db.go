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

	driver "modernc.org/sqlite" // SQLite 드라이버 (cgo 없음)
	lib "modernc.org/sqlite/lib"

	"github.com/rcnd-labs/lipot/internal/base/model"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// pools 는 DB 파일 하나의 쓰기 커넥션(1개)과 읽기 커넥션 풀이다.
type pools struct{ w, r *sql.DB }

// openPools 는 DB 파일을 열고 스키마를 최신으로 맞춘다. 파일과 디렉토리는 소유자만 읽을 수 있게 만든다.
func openPools(ctx context.Context, path string, migrations fs.FS) (p pools, err error) {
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
	if p.w, err = sql.Open("sqlite", dsn+"&_txlock=immediate"); err != nil {
		return p, fmt.Errorf("sqlite: open: %w", err)
	}
	p.w.SetMaxOpenConns(1)
	defer func() {
		if err != nil {
			_ = p.close()
		}
	}()
	if err = migrate(ctx, p.w, migrations); err != nil {
		return p, err
	}
	if p.r, err = sql.Open("sqlite", dsn+"&_pragma=query_only(1)"); err != nil {
		return p, fmt.Errorf("sqlite: open: %w", err)
	}
	p.r.SetMaxOpenConns(runtime.NumCPU())
	p.r.SetMaxIdleConns(runtime.NumCPU())
	return p, nil
}

func (p pools) close() error {
	var errs []error
	for _, db := range []*sql.DB{p.r, p.w} {
		if db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

// migrate 는 PRAGMA user_version 보다 큰 번호의 파일을 차례로 적용한다.
// DB 의 번호가 실행 파일이 아는 것보다 높으면 오류이다.
func migrate(ctx context.Context, db *sql.DB, files fs.FS) error {
	names, err := fs.Glob(files, "migrations/*.sql") // 이름 순
	if err != nil || len(names) == 0 {
		return fmt.Errorf("sqlite: no migrations: %w", err)
	}
	var current, latest int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("sqlite: read schema version: %w", err)
	}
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
		if err := apply(ctx, db, string(script), version); err != nil {
			return fmt.Errorf("sqlite: apply migration %s: %w", name, err)
		}
	}
	if current > latest {
		return fmt.Errorf("sqlite: db schema version %d is newer than this binary knows (%d)", current, latest)
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, script string, version int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, script); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(version)); err != nil {
		return err
	}
	return tx.Commit()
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
