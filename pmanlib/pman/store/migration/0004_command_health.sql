-- CommandHealth holds the health of a command's current run, written by every
-- healthcheck run. It is kept apart from CommandState because the fold
-- overwrites the CommandState row with the monitor's state.json, which knows
-- nothing of health. JSON is a model.HealthState; Status and FailingStreak
-- copy two of its fields for queries.
CREATE TABLE IF NOT EXISTS CommandHealth (
    ID              TEXT PRIMARY KEY,
    Status          TEXT NOT NULL,
    FailingStreak   INTEGER NOT NULL,
    JSON            TEXT NOT NULL,
    FOREIGN KEY (ID) REFERENCES CommandConfig(ID)
        ON DELETE CASCADE
        DEFERRABLE INITIALLY DEFERRED
);
