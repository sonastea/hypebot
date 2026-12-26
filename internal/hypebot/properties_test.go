package hypebot

import (
	"strconv"
	"testing"

	"github.com/sonastea/hypebot/internal/datastore/guild"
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
