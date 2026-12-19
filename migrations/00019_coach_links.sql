-- +goose Up
CREATE TABLE coach_links (
    id           BIGSERIAL PRIMARY KEY,
    owner_id     BIGINT NOT NULL CHECK (owner_id > 0),
    token_hash   BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    label        VARCHAR(60) NOT NULL,
    history_days INTEGER NOT NULL CHECK (history_days IN (7, 14, 30)),
    nutrition    BOOLEAN NOT NULL,
    training     BOOLEAN NOT NULL,
    recovery     BOOLEAN NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    CHECK (nutrition OR training OR recovery)
);
CREATE INDEX coach_links_owner_expiry_idx ON coach_links (owner_id, expires_at);

-- +goose Down
DROP TABLE coach_links;
