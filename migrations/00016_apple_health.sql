-- +goose Up
CREATE TABLE apple_health_connections (
    owner_id BIGINT PRIMARY KEY CHECK (owner_id > 0),
    setup_hash BYTEA UNIQUE,
    setup_expires_at TIMESTAMPTZ,
    sync_hash BYTEA UNIQUE,
    last_synced_at TIMESTAMPTZ,
    CHECK ((setup_hash IS NULL) = (setup_expires_at IS NULL))
);

-- +goose Down
DROP TABLE apple_health_connections;
