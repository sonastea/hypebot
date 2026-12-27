package database

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReleaseUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	require.Error(t, Upgrade(path))
	require.NoFileExists(t, path)
	old, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer old.Close()
	_, err = old.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE Guild(UID TEXT UNIQUE);
		CREATE TABLE User(guild_id TEXT, UID TEXT);
		CREATE TABLE Themesong(guild_id TEXT, user_id TEXT);
		INSERT INTO Guild VALUES('existing');`)
	require.NoError(t, err)
	require.NoError(t, Upgrade(path))
	require.NoError(t, Upgrade(path))
	snapshots, err := filepath.Glob(path + ".before-*.db")
	require.NoError(t, err)
	require.Len(t, snapshots, 1)
	copyDB, err := OpenReader(snapshots[0])
	require.NoError(t, err)
	defer copyDB.Close()
	for _, db := range []*sql.DB{old, copyDB} {
		var name string
		require.NoError(t, db.QueryRow("SELECT UID FROM Guild").Scan(&name))
		require.Equal(t, "existing", name)
	}
	var version int
	require.NoError(t, copyDB.QueryRow("PRAGMA user_version").Scan(&version))
	require.Zero(t, version)
	require.NoError(t, old.QueryRow("PRAGMA user_version").Scan(&version))
	require.Equal(t, len(migrations), version)
	_, err = old.Exec("PRAGMA user_version=9999")
	require.NoError(t, err)
	require.ErrorContains(t, Upgrade(path), "unsupported schema")
}

func TestMigrationRollback(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	defer db.Close()
	original := migrations
	t.Cleanup(func() { migrations = original })
	migrations = append(migrations, func(tx *sql.Tx) error {
		return errors.New("simulated migration failure")
	})
	require.ErrorContains(t, migrate(db), "simulated migration failure")
	var n int
	require.NoError(t, db.QueryRow("PRAGMA user_version").Scan(&n))
	require.Zero(t, n)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='Guild'").Scan(&n))
	require.Zero(t, n)
}

func TestUpgradeAndReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	reader, err := OpenReader(path)
	require.NoError(t, err)
	defer reader.Close()
	require.Error(t, reader.Ping())
	require.NoFileExists(t, path)
	legacy, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	_, err = legacy.Exec(`CREATE TABLE Guild(id INTEGER PRIMARY KEY, UID TEXT UNIQUE, Active INTEGER, UpdatedAt TEXT);
		INSERT INTO Guild(UID,Active) VALUES('kept',1)`)
	require.NoError(t, err)
	require.NoError(t, legacy.Close())
	for range 2 {
		writer, err := Open(path)
		require.NoError(t, err)
		var n int
		require.NoError(t, reader.QueryRow("SELECT PlayCount FROM Guild WHERE UID='kept'").Scan(&n))
		require.Zero(t, n)
		_, err = reader.Exec("DELETE FROM Guild")
		require.Error(t, err)
		_, err = writer.Exec("INSERT INTO DailyGuildStats(GuildID,Day) VALUES('kept',date('now')) ON CONFLICT DO NOTHING")
		require.NoError(t, err)
		require.NoError(t, reader.QueryRow("SELECT count(*) FROM DailyGuildStats").Scan(&n))
		require.Equal(t, 1, n)
		require.NoError(t, writer.Close())
	}
}

// resetConn forgets the shared connection so each test run opens its own.
func resetConn(t *testing.T) {
	t.Helper()
	reset := func() {
		if DB != nil {
			DB.Close()
		}
		DB, openErr, openOnce = nil, nil, sync.Once{}
	}
	reset()
	t.Cleanup(reset)
}

func TestGetDBConn(t *testing.T) {
	t.Setenv("HYPEBASE_PATH", "")
	resetConn(t)
	t.Chdir(t.TempDir())
	assert.NoFileExists(t, "hypebase.db", "importing the package must not create the database")

	db, err := GetDBConn()
	require.NoError(t, err)
	require.NotNil(t, db)
	assert.FileExists(t, "hypebase.db")

	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM Guild").Scan(&count), "schema is created")

	again, err := GetDBConn()
	require.NoError(t, err)
	assert.Same(t, db, again, "the connection is shared")
}
