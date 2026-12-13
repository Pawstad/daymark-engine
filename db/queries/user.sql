-- name: CreateUserProfile :one
INSERT INTO user_profiles (
    user_id,
    display_name,
    timezone,
    created_at,
    updated_at
) VALUES (
    $1,
    $2,
    $3,
    $4,
    $4
)
RETURNING
    user_id,
    display_name,
    timezone,
    created_at,
    updated_at;

-- name: GetUserProfileByUserID :one
SELECT
    u.id AS user_id,
    u.email,
    u.confirmed,
    up.display_name,
    up.timezone,
    up.created_at,
    up.updated_at
FROM users u
JOIN user_profiles up ON up.user_id = u.id
WHERE u.id = $1;

-- name: UpdateUserProfile :one
WITH updated AS (
    UPDATE user_profiles
    SET
        display_name = $2,
        timezone = $3,
        updated_at = $4
    WHERE user_id = $1
    RETURNING
        user_id,
        display_name,
        timezone,
        created_at,
        updated_at
)
SELECT
    u.id AS user_id,
    u.email,
    u.confirmed,
    up.display_name,
    up.timezone,
    up.created_at,
    up.updated_at
FROM updated up
JOIN users u ON u.id = up.user_id;