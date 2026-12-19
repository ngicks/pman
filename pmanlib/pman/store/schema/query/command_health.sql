-- name: GetCommandHealth :one
SELECT Status, FailingStreak, JSON FROM CommandHealth WHERE ID = ?;

-- name: ListCommandHealth :many
SELECT ID, JSON FROM CommandHealth;

-- name: UpsertCommandHealth :exec
INSERT INTO CommandHealth (ID, Status, FailingStreak, JSON) VALUES (?, ?, ?, ?)
    ON CONFLICT(ID) DO UPDATE SET
        Status = excluded.Status,
        FailingStreak = excluded.FailingStreak,
        JSON = excluded.JSON;
