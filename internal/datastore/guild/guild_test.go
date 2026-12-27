package guild

import (
	"testing"
	"time"

	"github.com/sonastea/hypebot/internal/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActivityRollbackAndConfiguredCounts(t *testing.T) {
	gs := NewGuildStore(testutils.NewStore(t))
	gs.Add("a")
	gs.Add("b")
	_, err := gs.DB().Exec(`
		INSERT INTO User(guild_id,UID) VALUES ('a','u'),('a','u'),('b','u');
		INSERT INTO Themesong(guild_id,user_id,Filepath) VALUES
			('a','u','one'),('a','u','two'),('b','u','three'),('b','v','');
		CREATE TRIGGER reject_count BEFORE UPDATE OF PlayCount ON User
		BEGIN SELECT RAISE(ABORT,'err'); END;`)
	require.NoError(t, err)
	require.Error(t, gs.Record("a", "u", Played, time.Now()))
	a, err := gs.Activity(t.Context())
	require.NoError(t, err)
	require.Zero(t, a.Songs.Total)
	require.Zero(t, a.Servers.Month)
	require.Equal(t, 2, a.Songs.Configured)
	require.Equal(t, 2, a.Users.Recorded)
	require.Equal(t, 1, a.Users.Unique)
	require.Equal(t, 1, a.Users.Configured)
	gs.Remove("a")
	a, err = gs.Activity(t.Context())
	require.NoError(t, err)
	require.Equal(t, 1, a.Songs.Configured)
	require.Equal(t, 1, a.Servers.Configured)
}

func TestGuildMembership(t *testing.T) {
	gs := NewGuildStore(testutils.NewStore(t))
	gs.Add("guild-a")
	gs.Add("guild-a")
	gs.Add("guild-b")

	g := gs.Get("guild-a")
	require.NotNil(t, g)
	assert.Equal(t, "guild-a", g.UID)
	assert.Equal(t, int8(1), g.Active)
	assert.NotEmpty(t, g.CreatedAt)
	assert.NotEmpty(t, g.UpdatedAt)

	gs.Remove("guild-a")
	removed := gs.Get("guild-a")
	require.NotNil(t, removed)
	assert.Equal(t, "guild-a", removed.UID, "leaving keeps guild history")
	assert.Equal(t, int8(0), removed.Active)

	other := gs.Get("guild-b")
	require.NotNil(t, other)
	assert.Equal(t, "guild-b", other.UID)
	assert.Equal(t, int8(1), other.Active, "leaving does not deactivate other guilds")

	total, ok := gs.GetTotalServed()
	require.True(t, ok)
	assert.Equal(t, uint64(2), total, "repeat joins don't increase the count")
}

func TestGetReturnsNilWhenQueryFails(t *testing.T) {
	store := testutils.NewStore(t)
	_, err := store.DB().Exec("DROP TABLE Guild")
	require.NoError(t, err)

	assert.Nil(t, NewGuildStore(store).Get("guild-a"))
}
