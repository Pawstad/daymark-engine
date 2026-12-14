-- +goose Up
DROP INDEX IF EXISTS idx_auth_sessions_user_active;

CREATE INDEX idx_auth_sessions_user_active
    ON auth_sessions (user_id)
    WHERE revoked_at IS NULL AND rotated_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_auth_sessions_user_active;

CREATE INDEX idx_auth_sessions_user_active
    ON auth_sessions (user_id)
    WHERE revoked_at IS NULL;
