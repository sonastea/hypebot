package database

import (
	"database/sql"
	"fmt"
	"sync"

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
    CREATE INDEX IF NOT EXISTS song_owner ON Themesong (guild_id, user_id);`

var (
	DB *sql.DB

	openOnce sync.Once
	openErr  error
)

// GetDBConn opens hypebase.db in the working directory on first use, creating
// it and its schema if needed, and returns the shared connection.
func GetDBConn() (*sql.DB, error) {
	openOnce.Do(func() {
		DB, openErr = Open("hypebase.db")
	})

	return DB, openErr
}

// Open sets up a database at path. Acquire the SQLite write lock at Begin
// so overlapping writes can wait before a song lookup starts a read.
func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=rwc&journal_mode=WAL&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	if _, err = db.Exec(Schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("setting up schema: %w", err)
	}
	return db, nil
}
