package hypebot

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/sonastea/hypebot/internal/database"
	"github.com/sonastea/hypebot/internal/datastore"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/datastore/themesong"
	"github.com/sonastea/hypebot/internal/datastore/user"
	"github.com/sonastea/hypebot/internal/testutils"
	"github.com/stretchr/testify/require"
)

func testBot(t *testing.T) *HypeBot {
	t.Helper()
	store := testutils.NewStore(t)
	return &HypeBot{
		db:         store.DB(),
		userStore:  user.NewUserStore(store),
		guildStore: guild.NewGuildStore(store),
		guilds:     newGuilds(),
	}
}

// The file and database must agree with the last successful command for
// each (guild, user), including after SQLite rejects a write.
func FuzzSongChanges(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 0, 4, 5, 6, 7})
	f.Add([]byte{0, 8, 12, 4})
	f.Add([]byte{8, 9, 2, 10, 6})
	f.Fuzz(func(t *testing.T, ops []byte) {
		t.Chdir(t.TempDir())
		hb := testBot(t)
		var want [4]string
		for n, op := range ops[:min(len(ops), 32)] {
			key := op & 3
			g, u := strconv.Itoa(int(key/2)), strconv.Itoa(int(key%2))
			fail := op&8 != 0
			_, err := hb.db.Exec(fmt.Sprintf("PRAGMA query_only = %t", fail))
			require.NoError(t, err)
			if op&4 == 0 {
				path := fmt.Sprintf("%d.dca", n)
				require.NoError(t, os.WriteFile(path, []byte(path), 0600))
				got := hb.setThemesong(path, g, u)
				if fail {
					require.Contains(t, []string{themesong.SONG_ADDED_FAIL, themesong.SONG_UPDATED_FAIL}, got)
				} else {
					require.Contains(t, []string{themesong.SONG_ADDED_SUCCESS, themesong.SONG_UPDATED_SUCCESS}, got)
					want[key] = path
				}
			} else {
				got := hb.removeThemesong(g, u)
				if !fail && want[key] != "" {
					require.Equal(t, themesong.SONG_REMOVED_SUCCESS, got)
					want[key] = ""
				} else {
					require.NotEqual(t, themesong.SONG_REMOVED_SUCCESS, got)
				}
			}
			count := 0
			for i, path := range want {
				got, ok := hb.userStore.GetThemesong(strconv.Itoa(i/2), strconv.Itoa(i%2))
				require.Equal(t, path != "", ok)
				require.Equal(t, path, got)
				if ok {
					count++
					data, err := os.ReadFile(path)
					require.NoError(t, err)
					require.Equal(t, path, string(data))
				}
			}
			files, err := os.ReadDir(".")
			require.NoError(t, err)
			require.Len(t, files, count)
		}
	})
}

func TestConcurrentSongChanges(t *testing.T) {
	t.Chdir(t.TempDir())
	for size := 2; size <= 32; size *= 2 {
		hb := testBot(t)
		var wg sync.WaitGroup
		for i := range size {
			path := fmt.Sprintf("%d.dca", i)
			require.NoError(t, os.WriteFile(path, nil, 0600))
			wg.Go(func() { hb.setThemesong(path, "g", "u") })
		}
		wg.Wait()
		var rows int
		require.NoError(t, hb.db.QueryRow("SELECT COUNT(*) FROM Themesong").Scan(&rows))
		require.Equal(t, 1, rows)
		path, ok := hb.userStore.GetThemesong("g", "u")
		require.True(t, ok)
		files, err := os.ReadDir(".")
		require.NoError(t, err)
		require.Len(t, files, 1)
		require.Equal(t, path, files[0].Name())
		require.NoError(t, os.Remove(path))
	}
}

func TestConcurrentMembershipAndSongWrites(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "concurrent.db"))
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(6)
	base, err := datastore.New(db)
	require.NoError(t, err)
	store := user.NewUserStore(base)
	var wg sync.WaitGroup
	for i := range 24 {
		id := strconv.Itoa(i)
		wg.Go(func() { store.Add(user.User{Guild_ID: "g", UID: id}) })
		wg.Go(func() {
			if _, _, err := themesong.Change(db, "g", id, id+".dca"); err != nil {
				t.Errorf("changing song for %s: %v", id, err)
			}
		})
	}
	wg.Wait()
	total, ok := store.GetTotalServed()
	require.True(t, ok)
	require.Equal(t, uint64(24), total)
	for i := range 24 {
		id := strconv.Itoa(i)
		path, ok := store.GetThemesong("g", id)
		require.True(t, ok)
		require.Equal(t, id+".dca", path)
	}
}

func TestLegacyMembershipAndSongDuplicates(t *testing.T) {
	for copies := 1; copies <= 8; copies++ {
		hb := testBot(t)
		for i := range copies {
			_, err := hb.db.Exec("INSERT INTO User (guild_id, UID) VALUES ('g', 'u')")
			require.NoError(t, err)
			var old any
			if i > 0 {
				old = strconv.Itoa(i)
			}
			_, err = hb.db.Exec("INSERT INTO Themesong (guild_id, user_id, Filepath) VALUES ('g', 'u', ?)", old)
			require.NoError(t, err)
		}
		hb.userStore.Add(user.User{Guild_ID: "g", UID: "u"})
		total, ok := hb.userStore.GetTotalServed()
		require.True(t, ok)
		require.Equal(t, uint64(1), total)
		_, err := hb.db.Exec("INSERT INTO Themesong (guild_id, user_id, Filepath) VALUES ('g', 'u', '')")
		require.NoError(t, err)
		path, found := hb.userStore.GetThemesong("g", "u")
		require.Equal(t, copies > 1, found)
		if found {
			require.Equal(t, strconv.Itoa(copies-1), path)
		}
		oldPath, msg, err := themesong.Change(hb.db, "g", "u", "new")
		require.NoError(t, err)
		require.Equal(t, path, oldPath)
		require.Equal(t, themesong.SONG_UPDATED_SUCCESS, msg)
		var count int
		require.NoError(t, hb.db.QueryRow("SELECT COUNT(*) FROM Themesong WHERE Filepath IS NOT 'new'").Scan(&count))
		require.Zero(t, count)
		previous, _, err := themesong.Change(hb.db, "g", "u", "")
		require.NoError(t, err)
		require.Equal(t, "new", previous)
		require.NoError(t, hb.db.QueryRow("SELECT COUNT(*) FROM Themesong").Scan(&count))
		require.Zero(t, count)
	}
}

func FuzzMembership(f *testing.F) {
	f.Add([]byte{0, 4, 0, 1, 5})
	f.Add([]byte{2, 2, 2, 3, 10, 11})
	f.Add([]byte{8, 9, 12, 13})
	f.Fuzz(func(t *testing.T, ops []byte) {
		hb := testBot(t)
		guilds := map[string]int8{}
		users := map[user.User]bool{}
		for _, op := range ops[:min(32, len(ops))] {
			id := strconv.Itoa(int(op & 1))
			switch op & 6 {
			case 0:
				hb.guildStore.Add(id)
				guilds[id] = 1
			case 4:
				hb.guildStore.Remove(id)
				if _, exists := guilds[id]; exists {
					guilds[id] = 0
				}
			default:
				u := user.User{Guild_ID: id, UID: strconv.Itoa(int(op >> 3))}
				hb.userStore.Add(u)
				users[u] = true
				require.True(t, hb.userStore.Find(id, u.UID))
			}
			total, ok := hb.userStore.GetTotalServed()
			require.True(t, ok)
			require.Equal(t, uint64(len(users)), total)
			for _, key := range []string{"0", "1"} {
				active, exists := guilds[key]
				found, err := hb.guildStore.Find(key)
				require.NoError(t, err)
				require.Equal(t, exists, found)
				g := hb.guildStore.Get(key)
				if exists {
					require.NotNil(t, g)
					require.Equal(t, active, g.Active)
				} else {
					require.Nil(t, g)
				}
			}
		}
	})
}

func TestClosedStores(t *testing.T) {
	hb := testBot(t)
	require.NoError(t, hb.db.Close())
	hb.guildStore.Add("g")
	hb.guildStore.Remove("g")
	require.Nil(t, hb.guildStore.Get("g"))
	hb.userStore.Add(user.User{Guild_ID: "g", UID: "u"})
	_, found := hb.userStore.GetThemesong("g", "u")
	require.False(t, found)
}
