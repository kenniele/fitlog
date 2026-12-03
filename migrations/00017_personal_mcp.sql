-- +goose Up
CREATE TABLE mcp_personal_connections (
    owner_id BIGINT PRIMARY KEY CHECK (owner_id > 0),
    login_hash TEXT UNIQUE,
    login_expires_at TIMESTAMPTZ,
    CHECK ((login_hash IS NULL) = (login_expires_at IS NULL))
);
-- Owner-only releases recognize only their original configuration binding.
-- A personal grant must remain unusable even during an application rollback.
ALTER TABLE mcp_oauth_grants
    ADD COLUMN personal_owner_id BIGINT REFERENCES mcp_personal_connections(owner_id) ON DELETE CASCADE,
    ADD CONSTRAINT mcp_personal_binding CHECK ((personal_owner_id IS NOT NULL) = (binding LIKE 'personal:%'));
CREATE INDEX mcp_oauth_personal_owner_idx ON mcp_oauth_grants(personal_owner_id) WHERE personal_owner_id IS NOT NULL;

-- +goose Down
DELETE FROM mcp_oauth_grants WHERE personal_owner_id IS NOT NULL;
ALTER TABLE mcp_oauth_grants DROP COLUMN personal_owner_id;
DROP TABLE mcp_personal_connections;
