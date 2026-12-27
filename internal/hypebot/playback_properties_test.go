package hypebot

import (
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/require"
)

type fakePlayer struct {
	onPlay       func(string) error
	onDisconnect func()
}

func (p fakePlayer) play(path string) error { return p.onPlay(path) }
func (p fakePlayer) disconnect() error      { p.onDisconnect(); return nil }

// Inject arrivals while the worker is joining, playing and disconnecting.
// Every accepted track gets one attempt in order, even after a failure.
func FuzzPlayback(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 0}, false)
	f.Add([]byte{1, 0, 0}, true)
	f.Add([]byte{}, true)
	f.Fuzz(func(t *testing.T, ops []byte, failFirstJoin bool) {
		hb := testBot(t)
		hb.guilds.add("g")
		ops = ops[:min(len(ops), 32)]
		var got, want []string
		var active, joins int
		var join func() (voicePlayer, error)
		enqueue := func(path string) {
			want = append(want, path)
			hb.queueTrack("g", "a", path, join)
		}
		addedOnPlay, addedOnDisconnect := false, false
		join = func() (voicePlayer, error) {
			require.Zero(t, active)
			joins++
			if joins == 1 {
				for i := range ops {
					enqueue(strconv.Itoa(i))
				}
				hb.queueTrack("g", "b", "wrong channel", join)
				if failFirstJoin {
					want = want[1:]
					return nil, errors.New("join failed")
				}
			}
			active++
			return fakePlayer{
				onPlay: func(path string) error {
					got = append(got, path)
					if !addedOnPlay {
						addedOnPlay = true
						enqueue("during playback")
					}
					if i, err := strconv.Atoi(path); err == nil && ops[i]&1 != 0 {
						return errors.New("missing track")
					}
					return nil
				},
				onDisconnect: func() {
					if !addedOnDisconnect {
						addedOnDisconnect = true
						enqueue("during disconnect")
					}
					active--
				},
			}, nil
		}
		enqueue("first")
		enqueue("after drain")
		require.Equal(t, want, got)
		require.Zero(t, active)
		playing, channel, queue := hb.guilds.playback("g").state()
		require.False(t, playing)
		require.Empty(t, channel)
		require.Empty(t, queue)
	})
}

func TestConcurrentPlayback(t *testing.T) {
	for size := 2; size <= 128; size *= 2 {
		hb := testBot(t)
		hb.guilds.add("g")
		var active, peak atomic.Int32
		var mu sync.Mutex
		var played []string
		join := func() (voicePlayer, error) {
			if active.Add(1) > 1 {
				peak.Store(1)
			}
			return fakePlayer{
				onPlay: func(path string) error {
					mu.Lock()
					played = append(played, path)
					mu.Unlock()
					return nil
				},
				onDisconnect: func() { active.Add(-1) },
			}, nil
		}
		var want []string
		var wg sync.WaitGroup
		for i := range size {
			path := strconv.Itoa(i)
			want = append(want, path)
			wg.Go(func() { hb.queueTrack("g", "a", path, join) })
		}
		wg.Wait()
		require.Zero(t, peak.Load(), "overlapping voice connections")
		require.Zero(t, active.Load())
		require.ElementsMatch(t, want, played)
	}
}

func TestGuildRemovalDuringPlayback(t *testing.T) {
	for _, outage := range []bool{false, true} {
		hb := testBot(t)
		hb.listenOnJoinServer(nil, &discordgo.GuildCreate{Guild: &discordgo.Guild{ID: "g"}})
		var played []string
		var join func() (voicePlayer, error)
		join = func() (voicePlayer, error) {
			return fakePlayer{
				onPlay: func(path string) error {
					played = append(played, path)
					if path == "first" {
						hb.queueTrack("g", "a", "pending", join)
						hb.listenOnLeaveServer(nil, &discordgo.GuildDelete{
							Guild: &discordgo.Guild{ID: "g", Unavailable: outage},
						})
					}
					return nil
				},
				onDisconnect: func() {},
			}, nil
		}
		hb.queueTrack("g", "a", "first", join)
		hb.queueTrack("g", "a", "next", join)
		if outage {
			require.Equal(t, []string{"first", "pending", "next"}, played)
		} else {
			require.Equal(t, []string{"first"}, played)
			require.False(t, hb.guilds.has("g"))
		}
		require.Equal(t, outage, hb.guildStore.Get("g").Active == 1)
	}
}

func TestRejoinWhileDisconnecting(t *testing.T) {
	hb := testBot(t)
	hb.listenOnJoinServer(nil, &discordgo.GuildCreate{Guild: &discordgo.Guild{ID: "g"}})
	var played []string
	var join func() (voicePlayer, error)
	join = func() (voicePlayer, error) {
		return fakePlayer{
			onPlay: func(path string) error {
				played = append(played, path)
				return nil
			},
			onDisconnect: func() {
				if len(played) == 1 {
					hb.listenOnLeaveServer(nil, &discordgo.GuildDelete{Guild: &discordgo.Guild{ID: "g"}})
					hb.listenOnJoinServer(nil, &discordgo.GuildCreate{Guild: &discordgo.Guild{ID: "g"}})
					hb.queueTrack("g", "a", "second", join)
					require.Len(t, played, 1, "still disconnecting")
				}
			},
		}, nil
	}
	hb.queueTrack("g", "a", "first", join)
	require.Equal(t, []string{"first", "second"}, played)
	require.Equal(t, int8(1), hb.guildStore.Get("g").Active)
}
