-- 메타 (조회 판정·만료·purge 때 값을 읽지 않기 위해 분리)
CREATE TABLE entry_meta (
    service_id           TEXT    NOT NULL,
    entry_key            TEXT    NOT NULL,
    version              INTEGER NOT NULL,
    created_at           INTEGER NOT NULL,   -- unix ms
    updated_at           INTEGER NOT NULL,
    expires_at           INTEGER,            -- NULL 이면 무제한
    ttl_ms               INTEGER NOT NULL,   -- 0 이면 무제한
    value_size           INTEGER NOT NULL,
    value_checksum       INTEGER NOT NULL,   -- CRC32C (uint32)
    created_by_app       TEXT    NOT NULL DEFAULT '',
    created_by_instance  TEXT    NOT NULL DEFAULT '',
    updated_by_app       TEXT    NOT NULL DEFAULT '',
    updated_by_instance  TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (service_id, entry_key)
) WITHOUT ROWID;
CREATE INDEX idx_meta_expires ON entry_meta (expires_at) WHERE expires_at IS NOT NULL;

-- 값 (큰 BLOB 이므로 rowid 테이블)
CREATE TABLE entry_value (
    service_id TEXT NOT NULL,
    entry_key  TEXT NOT NULL,
    value      BLOB NOT NULL,
    PRIMARY KEY (service_id, entry_key)
);

-- 태그
CREATE TABLE entry_tag (
    service_id TEXT NOT NULL,
    entry_key  TEXT NOT NULL,
    tag_key    TEXT NOT NULL,
    tag_value  TEXT NOT NULL,
    PRIMARY KEY (service_id, entry_key, tag_key)
) WITHOUT ROWID;
CREATE INDEX idx_tag_lookup ON entry_tag (service_id, tag_key, tag_value, entry_key);

-- 서비스별 저장 항목 수
CREATE TABLE service_usage (
    service_id  TEXT    NOT NULL PRIMARY KEY,
    entry_count INTEGER NOT NULL
) WITHOUT ROWID;
