package database

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const Schema string = `
    CREATE TABLE IF NOT EXISTS Guild (
    "id" INTEGER,
    "UID" TEXT NOT NULL UNIQUE,
    "active" INTEGER DEFAULT 1,
    "createdAt"	TEXT DEFAULT CURRENT_TIMESTAMP,
    "updatedAt"	TEXT DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT "Guild_PK" PRIMARY KEY("id" AUTOINCREMENT)
    );

    CREATE TABLE IF NOT EXISTS User (
    "id" INTEGER NOT NULL,
    "UID" TEXT NOT NULL,
    "guild_id" TEXT NOT NULL,
    "createdAt"	TEXT DEFAULT CURRENT_TIMESTAMP,
    "updatedAt"	TEXT DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT "User_PK" PRIMARY KEY("id" AUTOINCREMENT)
    );

    CREATE TABLE IF NOT EXISTS Themesong (
    "id"       INTEGER NOT NULL,
    "guild_id" TEXT NOT NULL,
    "user_id"  TEXT NOT NULL,
    "Filepath" TEXT,
    CONSTRAINT "Guild_PK" PRIMARY KEY("id" AUTOINCREMENT)
    FOREIGN KEY ("Guild_ID") REFERENCES Guild(UID)
    FOREIGN KEY ("User_ID") REFERENCES User(UID)
    );
    CREATE INDEX IF NOT EXISTS user_membership ON User (guild_id, UID);
    CREATE INDEX IF NOT EXISTS song_owner ON Themesong (guild_id, user_id);
    CREATE TABLE IF NOT EXISTS DailyGuildStats (
        GuildID TEXT NOT NULL,
        Day TEXT NOT NULL,
        Plays INTEGER NOT NULL DEFAULT 0,
        Failures INTEGER NOT NULL DEFAULT 0,
        Dropped INTEGER NOT NULL DEFAULT 0,
        PRIMARY KEY (Day, GuildID)
    );`

var (
	DB *sql.DB

	openOnce sync.Once
	openErr  error
)

// GetDBConn opens hypebase.db in the working directory on first use, creating
// it and its schema if needed, and returns the shared connection.
func GetDBConn() (*sql.DB, error) {
	openOnce.Do(func() {
		DB, openErr = Open(Path())
	})

	return DB, openErr
}

func Path() string {
	if path := os.Getenv("HYPEBASE_PATH"); path != "" {
		return path
	}
	return "hypebase.db"
}

// Only the bot owns migrations and journal configuration.
func OpenReader(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", "file:"+path+"?mode=ro&_query_only=1")
}

// Open sets up a database at path. Acquire the SQLite write lock at Begin
// so overlapping writes can wait before a song lookup starts a read.
func Open(path string) (*sql.DB, error) {
	return open(path, false)
}

// Upgrade runs in the release image without a Discord token. Never create a
// database here: a missing production mount must fail the deployment.
func Upgrade(path string) error {
	db, err := open(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	return check(db)
}

func check(db *sql.DB) error {
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("SQLite integrity check: %s", result)
	}
	return nil
}

func open(path string, deployment bool) (*sql.DB, error) {
	mode := "rwc"
	if deployment {
		mode = "rw"
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode="+mode+"&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	if deployment {
		if err := prepareUpgrade(db, path); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err = migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("setting up schema: %w", err)
	}
	return db, nil
}

// Keep migrations append-only. A release can run while the previous version
// still serves traffic, so changes must remain backwards compatible.
var migrations = []func(*sql.Tx) error{addActivity}

func prepareUpgrade(db *sql.DB, path string) error {
	if err := check(db); err != nil {
		return err
	}
	var version, tables int
	if err := db.QueryRow(`SELECT user_version, (SELECT count(*) FROM sqlite_master
		WHERE type='table' AND lower(name) IN ('guild','user','themesong')) FROM pragma_user_version`).Scan(&version, &tables); err != nil {
		return err
	}
	if tables != 3 {
		return fmt.Errorf("expected an existing HypeBot database at %s", path)
	}
	if version < len(migrations) {
		// SQLite takes a consistent snapshot including committed WAL frames.
		backup := fmt.Sprintf("%s.before-v%d-%d.db", path, version+1, time.Now().UnixNano())
		if _, err := db.Exec("VACUUM INTO ?", backup); err != nil {
			return fmt.Errorf("pre-migration backup: %w", err)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	for ; version < len(migrations); version++ {
		if err := migrations[version](tx); err != nil {
			return fmt.Errorf("migration %d: %w", version+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func addActivity(tx *sql.Tx) error {
	if _, err := tx.Exec(Schema); err != nil {
		return err
	}
	for _, table := range []string{"Guild", "User"} {
		for _, column := range []struct{ name, definition string }{
			{"LastPlayedAt", "TEXT"},
			{"PlayCount", "INTEGER NOT NULL DEFAULT 0"},
		} {
			var exists bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ? COLLATE NOCASE)`,
				table, column.name).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column.name + " " + column.definition); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
