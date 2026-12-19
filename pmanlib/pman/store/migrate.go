package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ngicks/pman/pmanlib/pman/store/gen/query"
	"github.com/ngicks/pman/pmanlib/pman/store/migration"
)

// Migrate runs all pending schema migrations.
func (s *Store) Migrate(ctx context.Context) error {
	return runMigrations(ctx, s.db)
}

// runMigrations applies every pending migration in one transaction that holds
// the database's write lock from its start. The schema version is read after
// the lock is taken: two processes that open one outdated or fresh database at
// once would otherwise both read the old version and both replay the chain,
// and the second would fail on the first's schema changes. The loser of the
// lock waits, reads the new version and applies nothing.
//
// A file lock is not used: SQLite's own lock already serializes the writers,
// and readers see the schema before or after the whole chain, never between
// two migrations.
func runMigrations(ctx context.Context, db *sql.DB) error {
	return withWriteLock(ctx, db, func(conn *sql.Conn) error {
		ver, err := currentSchemaVersion(ctx, conn)
		if err != nil {
			return err
		}
		return applyPending(ctx, conn, ver)
	})
}

// initFreshSchema replays the whole chain into a database without any table.
// It decides what the database is after it holds the write lock. A database
// that another process initialized meanwhile is left as it is, for the
// caller's version check. A pre-DBConfig legacy database is not migrated here:
// an open migrates nothing that holds data.
func initFreshSchema(ctx context.Context, db *sql.DB) error {
	return withWriteLock(ctx, db, func(conn *sql.Conn) error {
		exists, err := dbConfigExists(ctx, conn)
		if err != nil || exists {
			return err
		}
		legacy, err := commandConfigExists(ctx, conn)
		if err != nil {
			return err
		}
		if legacy {
			return errors.New(
				"database needs migration (no DBConfig table found), run 'pman migrate'",
			)
		}
		return applyPending(ctx, conn, 0)
	})
}

// withWriteLock runs fn in one transaction that holds the database's write
// lock from its start, and commits when fn returns nil.
func withWriteLock(ctx context.Context, db *sql.DB, fn func(conn *sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := fn(conn); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	committed = true
	return nil
}

func applyPending(ctx context.Context, db query.DBTX, ver int) error {
	if ver > schemaVersion {
		return fmt.Errorf(
			"database schema version %d is newer than supported version %d",
			ver,
			schemaVersion,
		)
	}
	for _, m := range migration.All() {
		if m.Version <= ver {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := applyMigration(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

// applyMigration executes a single migration and stamps its version. The
// DBConfig row is upserted so the first migration (which creates the DBConfig
// table) inserts it and later migrations update it.
func applyMigration(ctx context.Context, db query.DBTX, m migration.Migration) error {
	if _, err := db.ExecContext(ctx, m.SQL); err != nil {
		return fmt.Errorf("migration to v%d: %w", m.Version, err)
	}
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO DBConfig (ID, SchemaVersion) VALUES (1, ?)
			ON CONFLICT(ID) DO UPDATE SET SchemaVersion = excluded.SchemaVersion`,
		m.Version,
	); err != nil {
		return fmt.Errorf("update schema version to %d: %w", m.Version, err)
	}
	return nil
}

// currentSchemaVersion reports the version the migration chain should resume
// from: 0 for a fresh database (the whole chain replays), or the version stored
// in DBConfig. A pre-DBConfig legacy database (CommandConfig present, no
// DBConfig) is bootstrapped to version 1 so only later migrations replay.
func currentSchemaVersion(ctx context.Context, db query.DBTX) (int, error) {
	exists, err := dbConfigExists(ctx, db)
	if err != nil {
		return 0, err
	}
	if exists {
		return readSchemaVersion(ctx, db)
	}

	legacy, err := commandConfigExists(ctx, db)
	if err != nil {
		return 0, err
	}
	if !legacy {
		// Truly fresh database: replay the whole chain from version 0.
		return 0, nil
	}
	if err := bootstrapLegacyDBConfig(ctx, db); err != nil {
		return 0, err
	}
	return 1, nil
}

// bootstrapLegacyDBConfig creates the DBConfig table and stamps version 1 for a
// pre-DBConfig database so the remaining migrations can run against it. It
// runs inside the migration's transaction: a crash between the two statements
// would otherwise leave DBConfig existing but empty, wedging every future open
// on readSchemaVersion.
//
// The DDL mirrors DBConfig in migration/0001_init.sql; that file is the
// source of truth and TestSchemaSQLMatchesMigrationChain guards the final schema.
func bootstrapLegacyDBConfig(ctx context.Context, db query.DBTX) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS DBConfig (
		ID            INTEGER PRIMARY KEY NOT NULL,
		SchemaVersion INTEGER NOT NULL,
		CHECK (ID IN (1))
	)`); err != nil {
		return fmt.Errorf("create DBConfig table: %w", err)
	}
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO DBConfig (ID, SchemaVersion) VALUES (1, 1)`,
	); err != nil {
		return fmt.Errorf("insert initial DBConfig: %w", err)
	}
	return nil
}
