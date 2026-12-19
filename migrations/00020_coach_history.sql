-- +goose Up
-- Older images still require an integer history_days after an image rollback.
ALTER TABLE coach_links
    ADD COLUMN all_history BOOLEAN NOT NULL DEFAULT false,
    ALTER COLUMN expires_at DROP NOT NULL;

-- +goose Down
-- Restore only narrower permissions on rollback.
UPDATE coach_links SET expires_at = now() WHERE expires_at IS NULL;
ALTER TABLE coach_links
    DROP COLUMN all_history,
    ALTER COLUMN expires_at SET NOT NULL;
