package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rcnd-labs/rcnd-go/dbs"

	"github.com/rcnd-labs/lipot/internal/base/model"
	"github.com/rcnd-labs/lipot/internal/repository/store"
)

const tokenColumns = `token, kind, service_id, app_id, instance_id, key_id, status,
 issued_at, expires_at, orig_expires_at, replaced_at`

// appTokens 는 App ID 하나의 Token 조건이다.
const appTokens = ` WHERE kind = :kind AND service_id = :service_id AND app_id = :app_id`

type tokenRow struct {
	Token         string        `db:"token"`
	Kind          string        `db:"kind"`
	ServiceID     string        `db:"service_id"`
	AppID         string        `db:"app_id"`
	InstanceID    string        `db:"instance_id"`
	KeyID         string        `db:"key_id"`
	Status        string        `db:"status"`
	IssuedAt      int64         `db:"issued_at"`
	ExpiresAt     int64         `db:"expires_at"`
	OrigExpiresAt int64         `db:"orig_expires_at"`
	ReplacedAt    sql.NullInt64 `db:"replaced_at"`
}

func (r tokenRow) model() model.TokenRecord {
	rec := model.TokenRecord{
		Token: r.Token, Kind: model.TokenKind(r.Kind), ServiceID: r.ServiceID, AppID: r.AppID,
		InstanceID: r.InstanceID, KeyID: r.KeyID, Status: model.TokenStatus(r.Status),
		IssuedAt: fromMillis(r.IssuedAt), ExpiresAt: fromMillis(r.ExpiresAt), OrigExpiresAt: fromMillis(r.OrigExpiresAt),
	}
	if r.ReplacedAt.Valid {
		rec.ReplacedAt = fromMillis(r.ReplacedAt.Int64)
	}
	return rec
}

// TokenStore 는 SQLite 의 store.TokenStore 이다. 쓰기는 드물어 그룹 커밋을 쓰지 않는다.
type TokenStore struct{ db pools }

var _ store.TokenStore = (*TokenStore)(nil)

// OpenToken 은 path 의 Token 저장소를 연다.
func OpenToken(ctx context.Context, path string) (*TokenStore, error) {
	db, err := openPools(ctx, path, migrationsFor("token"), Tuning{})
	if err != nil {
		return nil, err
	}
	return &TokenStore{db: db}, nil
}

func (s *TokenStore) Close() error { return s.db.close() }

// Ping 은 DB 를 읽을 수 있는지 확인한다.
func (s *TokenStore) Ping(ctx context.Context) error {
	_, err := dbs.SelectOne[int](ctx, s.db.r, "SELECT count(*) FROM tokens WHERE token = ''", nil)
	return storeError(err)
}

func tokenList(ctx context.Context, db *dbs.DB, query string, p dbs.P) ([]model.TokenRecord, error) {
	rows, err := dbs.Select[tokenRow](ctx, db, query, p)
	if err != nil {
		return nil, storeError(err)
	}
	out := make([]model.TokenRecord, len(rows))
	for i, r := range rows {
		out[i] = r.model()
	}
	return out, nil
}

// Issue 는 같은 App ID 의 active Token 을 폐기(같은 인스턴스)하거나 교체(다른 인스턴스)하고 새 Token 을 넣는다.
// 유효한 Token 이 없는 App ID 는 새 App ID 로 보고 MaxApps 를 확인한다. (service Token 만)
func (s *TokenStore) Issue(ctx context.Context, req model.IssueRequest) (model.IssueResult, error) {
	rec, now := req.Record, req.Now.UnixMilli()
	key := dbs.P{"kind": string(rec.Kind), "service_id": rec.ServiceID, "app_id": rec.AppID}
	var replaced []model.TokenRecord

	err := dbs.RunTx(ctx, s.db.w, func(ctx context.Context) error {
		cur, err := tokenList(ctx, s.db.w, `/* token.current */ SELECT `+tokenColumns+` FROM tokens`+appTokens+` AND status = 'active'`, key)
		if err != nil {
			return err
		}
		if rec.Kind == model.TokenService && (len(cur) == 0 || cur[0].ExpiresAt.UnixMilli() <= now) {
			n, err := dbs.SelectOne[int](ctx, s.db.w, `/* token.countApps */ SELECT count(*) FROM tokens
 WHERE kind = :kind AND service_id = :service_id AND status = 'active' AND expires_at > :now`,
				dbs.P{"kind": string(rec.Kind), "service_id": rec.ServiceID, "now": now})
			if err != nil {
				return err
			}
			if n >= req.MaxApps {
				return model.ErrMaxAppsExceeded
			}
		}
		for _, old := range cur {
			if old.InstanceID == rec.InstanceID {
				old.Status = model.TokenRevoked
			} else {
				old.Status, old.ReplacedAt = model.TokenReplaced, fromMillis(now)
				if limit := fromMillis(now + req.ReplacedGrace.Milliseconds()); limit.Before(old.ExpiresAt) {
					old.ExpiresAt = limit
				}
			}
			p := dbs.P{"token": old.Token, "status": string(old.Status), "expires_at": old.ExpiresAt.UnixMilli(), "replaced_at": nil}
			if !old.ReplacedAt.IsZero() {
				p["replaced_at"] = old.ReplacedAt.UnixMilli()
			}
			if _, err := dbs.Update(ctx, s.db.w, `/* token.retire */ UPDATE tokens
 SET status = :status, expires_at = :expires_at, replaced_at = :replaced_at WHERE token = :token`, p); err != nil {
				return err
			}
			replaced = append(replaced, old)
		}
		_, err = dbs.Insert(ctx, s.db.w, `/* token.insert */ INSERT INTO tokens (`+tokenColumns+`)
 VALUES (:token, :kind, :service_id, :app_id, :instance_id, :key_id, :status, :issued_at, :expires_at, :orig_expires_at, NULL)`,
			dbs.P{"token": rec.Token, "kind": string(rec.Kind), "service_id": rec.ServiceID, "app_id": rec.AppID,
				"instance_id": rec.InstanceID, "key_id": rec.KeyID, "status": string(rec.Status),
				"issued_at": rec.IssuedAt.UnixMilli(), "expires_at": rec.ExpiresAt.UnixMilli(),
				"orig_expires_at": rec.OrigExpiresAt.UnixMilli()})
		return err
	})
	if err != nil {
		return model.IssueResult{}, storeError(err)
	}
	return model.IssueResult{Issued: rec, Replaced: replaced}, nil
}

func (s *TokenStore) Get(ctx context.Context, token string) (model.TokenRecord, error) {
	row, err := dbs.SelectOne[tokenRow](ctx, s.db.r, `/* token.get */ SELECT `+tokenColumns+` FROM tokens WHERE token = :token`,
		dbs.P{"token": token})
	if errors.Is(err, dbs.ErrNotFound) {
		return model.TokenRecord{}, model.ErrTokenNotFound
	}
	if err != nil {
		return model.TokenRecord{}, storeError(err)
	}
	return row.model(), nil
}

func (s *TokenStore) Revoke(ctx context.Context, token string, _ time.Time) error {
	n, err := dbs.Update(ctx, s.db.w, `/* token.revoke */ UPDATE tokens SET status = 'revoked' WHERE token = :token`,
		dbs.P{"token": token})
	if err != nil {
		return storeError(err)
	}
	if n == 0 {
		return model.ErrTokenNotFound
	}
	return nil
}

func (s *TokenStore) RevokeApp(ctx context.Context, kind model.TokenKind, serviceID, appID string, now time.Time) ([]model.TokenRecord, error) {
	p := dbs.P{"kind": string(kind), "service_id": serviceID, "app_id": appID, "now": now.UnixMilli()}
	const usable = appTokens + ` AND status <> 'revoked' AND expires_at > :now`
	var revoked []model.TokenRecord
	err := dbs.RunTx(ctx, s.db.w, func(ctx context.Context) (err error) {
		revoked, err = tokenList(ctx, s.db.w, `/* token.usable */ SELECT `+tokenColumns+` FROM tokens`+usable+` ORDER BY issued_at`, p)
		if err != nil {
			return err
		}
		if len(revoked) == 0 {
			return model.ErrAppNotFound
		}
		_, err = dbs.Update(ctx, s.db.w, `/* token.revokeApp */ UPDATE tokens SET status = 'revoked'`+usable, p)
		return err
	})
	if err != nil {
		return nil, storeError(err)
	}
	for i := range revoked {
		revoked[i].Status = model.TokenRevoked
	}
	return revoked, nil
}

func (s *TokenStore) ListApps(ctx context.Context, serviceID string, includeInactive bool, now time.Time) ([]model.TokenRecord, error) {
	query := `/* token.listApps */ SELECT ` + tokenColumns + ` FROM tokens WHERE service_id = :service_id AND kind = 'service'`
	p := dbs.P{"service_id": serviceID}
	if !includeInactive {
		query += ` AND status = 'active' AND expires_at > :now`
		p["now"] = now.UnixMilli()
	}
	return tokenList(ctx, s.db.r, query+` ORDER BY app_id, issued_at, token`, p)
}

func (s *TokenStore) LoadActive(ctx context.Context, now time.Time) ([]model.TokenRecord, error) {
	return tokenList(ctx, s.db.r, `/* token.loadActive */ SELECT `+tokenColumns+` FROM tokens
 WHERE status IN ('active', 'replaced') AND orig_expires_at > :now`, dbs.P{"now": now.UnixMilli()})
}

func (s *TokenStore) PurgeExpired(ctx context.Context, olderThan time.Time, limit int) (int, error) {
	n, err := dbs.Delete(ctx, s.db.w, `/* token.purge */ DELETE FROM tokens WHERE token IN
 (SELECT token FROM tokens WHERE orig_expires_at <= :older_than LIMIT :limit)`,
		dbs.P{"older_than": olderThan.UnixMilli(), "limit": limit})
	return int(n), storeError(err)
}
