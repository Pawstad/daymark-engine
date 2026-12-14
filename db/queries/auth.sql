-- name: CreateUser :one
INSERT INTO users (
    id,
    email,
    password_hash,
    confirmed,
    created_at,
    updated_at
) VALUES (
    sqlc.arg(id)::uuid,
    lower(sqlc.arg(email)::text),
    sqlc.arg(password_hash)::text,
    FALSE,
    sqlc.arg(created_at)::timestamptz,
    sqlc.arg(created_at)::timestamptz
)
RETURNING
    id,
    email,
    password_hash,
    confirmed,
    confirm_selector,
    confirm_verifier,
    recover_selector,
    recover_verifier,
    recover_expiry,
    attempt_count,
    last_attempt,
    locked_until,
    created_at,
    updated_at;

-- name: GetUserByEmail :one
SELECT
    id,
    email,
    password_hash,
    confirmed,
    confirm_selector,
    confirm_verifier,
    recover_selector,
    recover_verifier,
    recover_expiry,
    attempt_count,
    last_attempt,
    locked_until,
    created_at,
    updated_at
FROM users
WHERE email = lower(sqlc.arg(email)::text);

-- name: GetUserByID :one
SELECT
    id,
    email,
    password_hash,
    confirmed,
    confirm_selector,
    confirm_verifier,
    recover_selector,
    recover_verifier,
    recover_expiry,
    attempt_count,
    last_attempt,
    locked_until,
    created_at,
    updated_at
FROM users
WHERE id = $1;

-- name: UpdateUserAuthState :one
UPDATE users
SET
    password_hash = $2,
    confirmed = $3,
    confirm_selector = $4,
    confirm_verifier = $5,
    recover_selector = $6,
    recover_verifier = $7,
    recover_expiry = $8,
    attempt_count = $9,
    last_attempt = $10,
    locked_until = $11,
    updated_at = $12
WHERE id = $1
RETURNING
    id,
    email,
    password_hash,
    confirmed,
    confirm_selector,
    confirm_verifier,
    recover_selector,
    recover_verifier,
    recover_expiry,
    attempt_count,
    last_attempt,
    locked_until,
    created_at,
    updated_at;

-- name: UpdateUserPasswordHash :exec
UPDATE users
SET
    password_hash = $2,
    updated_at = $3
WHERE id = $1;

-- name: RecordFailedLoginAttempt :one
UPDATE users
SET
    attempt_count = CASE
        WHEN locked_until IS NOT NULL AND locked_until <= sqlc.arg(now)::timestamptz THEN 1
        ELSE attempt_count + 1
    END,
    last_attempt = sqlc.arg(now)::timestamptz,
    locked_until = CASE
        WHEN locked_until IS NOT NULL AND locked_until > sqlc.arg(now)::timestamptz THEN locked_until
        WHEN (
            CASE
                WHEN locked_until IS NOT NULL AND locked_until <= sqlc.arg(now)::timestamptz THEN 1
                ELSE attempt_count + 1
            END
        ) >= sqlc.arg(max_attempts)::int THEN sqlc.arg(lock_until)::timestamptz
        ELSE NULL
    END,
    updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id)::uuid
RETURNING id, attempt_count, last_attempt, locked_until;

-- name: ResetLoginAttempts :exec
UPDATE users
SET
    attempt_count = 0,
    locked_until = NULL,
    updated_at = $2
WHERE id = $1;

-- name: CreateSession :one
INSERT INTO auth_sessions (
    id,
    user_id,
    family_id,
    client_type,
    access_token_hash,
    refresh_token_hash,
    user_agent,
    ip_address,
    expires_at,
    refresh_expires_at,
    created_at
) VALUES (
    $1,
    $2,
    $3,
    $4,
    $5,
    $6,
    $7,
    $8,
    $9,
    $10,
    $11
)
RETURNING
    id,
    user_id,
    family_id,
    client_type,
    access_token_hash,
    refresh_token_hash,
    user_agent,
    ip_address,
    expires_at,
    refresh_expires_at,
    rotated_at,
    revoked_at,
    created_at;

-- name: GetSessionByAccessHash :one
SELECT
    id,
    user_id,
    family_id,
    client_type,
    access_token_hash,
    refresh_token_hash,
    user_agent,
    ip_address,
    expires_at,
    refresh_expires_at,
    rotated_at,
    revoked_at,
    created_at
FROM auth_sessions
WHERE access_token_hash = $1;

-- name: GetSessionByRefreshHash :one
SELECT
    id,
    user_id,
    family_id,
    client_type,
    access_token_hash,
    refresh_token_hash,
    user_agent,
    ip_address,
    expires_at,
    refresh_expires_at,
    rotated_at,
    revoked_at,
    created_at
FROM auth_sessions
WHERE refresh_token_hash = $1;

-- name: MarkSessionRotated :execrows
UPDATE auth_sessions
SET rotated_at = $2
WHERE id = $1
  AND rotated_at IS NULL
  AND revoked_at IS NULL;

-- name: RevokeSessionByIDAndUser :one
UPDATE auth_sessions
SET revoked_at = $3
WHERE id = $1
  AND user_id = $2
  AND revoked_at IS NULL
RETURNING id, access_token_hash;

-- name: RevokeSessionFamily :many
UPDATE auth_sessions
SET revoked_at = $2
WHERE family_id = $1
  AND revoked_at IS NULL
RETURNING access_token_hash;

-- name: RevokeAllUserSessions :many
UPDATE auth_sessions
SET revoked_at = $2
WHERE user_id = $1
  AND revoked_at IS NULL
  AND rotated_at IS NULL
RETURNING access_token_hash;

-- name: DeleteExpiredSessions :execrows
DELETE FROM auth_sessions
WHERE (refresh_expires_at IS NOT NULL AND refresh_expires_at <= sqlc.arg(now)::timestamptz)
   OR (refresh_expires_at IS NULL AND expires_at <= sqlc.arg(now)::timestamptz)
   OR (revoked_at IS NOT NULL AND revoked_at <= sqlc.arg(revoked_before)::timestamptz);

-- name: ListActiveSessionsByUser :many
SELECT
    id,
    user_id,
    family_id,
    client_type,
    user_agent,
    ip_address,
    expires_at,
    created_at
FROM auth_sessions
WHERE user_id = $1
  AND revoked_at IS NULL
  AND rotated_at IS NULL
  AND expires_at > $2
ORDER BY created_at DESC;