package themesong_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/sonastea/hypebot/internal/datastore/themesong"
	"github.com/sonastea/hypebot/internal/datastore/user"
	"github.com/sonastea/hypebot/internal/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestThemesongLifecycle(t *testing.T) {
	store := testutils.NewStore(t)
	db := store.DB()
	us := user.NewUserStore(store)

	checkSong := func(guild, user, want string) {
		t.Helper()
		path, found := us.GetThemesong(guild, user)
		assert.Equal(t, want != "", found, "song exists for %s/%s", guild, user)
		assert.Equal(t, want, path, "song path for %s/%s", guild, user)
	}

	change := func(path, guild, user, previous string) string {
		t.Helper()
		old, msg, err := themesong.Change(db, guild, user, path)
		require.NoError(t, err)
		require.Equal(t, previous, old)
		return msg
	}
	require.Equal(t, "Added themesong ✅", change("original.dca", "guild-a", "user-a", ""))
	require.Equal(t, "Added themesong ✅", change("other-user.dca", "guild-a", "user-b", ""))
	require.Equal(t, "Added themesong ✅", change("other-guild.dca", "guild-b", "user-a", ""))
	checkSong("guild-a", "user-a", "original.dca")

	require.Equal(t, "Updated themesong ✅", change("replacement.dca", "guild-a", "user-a", "original.dca"))
	checkSong("guild-a", "user-a", "replacement.dca")
	checkSong("guild-a", "user-b", "other-user.dca")
	checkSong("guild-b", "user-a", "other-guild.dca")

	require.Equal(t, "Removed themesong ❌", change("", "guild-a", "user-a", "replacement.dca"))
	checkSong("guild-a", "user-a", "")
	checkSong("guild-a", "user-b", "other-user.dca")
	checkSong("guild-b", "user-a", "other-guild.dca")

	assert.Equal(t, "You have not set a themesong with HypeBot.", change("", "guild-a", "user-a", ""))
}

func TestFailedCommitRetainsPreviousFile(t *testing.T) {
	// In rollback journal mode a reader permits UPDATE but blocks COMMIT.
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "songs.db")+"?_journal_mode=DELETE&_busy_timeout=0")
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE Themesong (id INTEGER PRIMARY KEY, guild_id, user_id, Filepath);
		INSERT INTO Themesong VALUES (1, 'g', 'u', 'old')`)
	require.NoError(t, err)
	reader, err := db.Begin()
	require.NoError(t, err)
	defer reader.Rollback()
	_, err = themesong.Lookup(reader, "g", "u")
	require.NoError(t, err)
	previous, message, err := themesong.Change(db, "g", "u", "new")
	require.Error(t, err)
	require.Empty(t, previous)
	require.Equal(t, themesong.SONG_UPDATED_FAIL, message)
	path, err := themesong.Lookup(db, "g", "u")
	require.NoError(t, err)
	require.Equal(t, "old", path)
}
