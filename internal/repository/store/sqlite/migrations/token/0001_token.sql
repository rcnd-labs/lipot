-- 시각은 Unix 밀리초이다.
CREATE TABLE tokens (
    token            TEXT    NOT NULL PRIMARY KEY,
    kind             TEXT    NOT NULL,            -- 'service' | 'admin'
    service_id       TEXT    NOT NULL DEFAULT '', -- admin 은 ''
    app_id           TEXT    NOT NULL,
    instance_id      TEXT    NOT NULL,
    key_id           TEXT    NOT NULL,
    status           TEXT    NOT NULL,            -- 'active' | 'replaced' | 'revoked'
    issued_at        INTEGER NOT NULL,
    expires_at       INTEGER NOT NULL,            -- 현재 유효 한도 (replaced 는 단축된 값)
    orig_expires_at  INTEGER NOT NULL,            -- 발급 때의 만료시각 (TOKEN_REPLACED 구분용)
    replaced_at      INTEGER
) WITHOUT ROWID;
CREATE UNIQUE INDEX uq_tokens_active_app ON tokens (kind, service_id, app_id) WHERE status = 'active';
CREATE INDEX idx_tokens_service ON tokens (service_id, app_id);
CREATE INDEX idx_tokens_exp ON tokens (orig_expires_at);
