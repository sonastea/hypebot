package hypebot

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/robrotheram/dca"
	"github.com/sonastea/hypebot/internal/datastore/user"
	"github.com/sonastea/hypebot/internal/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// dcaFrames encodes frames in the length-prefixed format read by dca.Decoder.
func dcaFrames(t *testing.T, frames ...[]byte) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	for _, f := range frames {
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, int16(len(f))))
		buf.Write(f)
	}
	return &buf
}

func (p *playback) enqueue(channel, path string) enqueueResult {
	return p.enqueueTrack(channel, track{path: path})
}

func (hb *HypeBot) queueTrack(id, channel, path string, join func() (voicePlayer, error)) {
	hb.playOrQueue(id, channel, track{path: path}, join)
}

func TestPlaybackAccounting(t *testing.T) {
	hb := testBot(t)
	hb.guildStore.Add("g")
	for _, id := range []string{"a", "b", "c"} {
		hb.userStore.Add(user.User{Guild_ID: "g", UID: id})
	}
	var join func() (voicePlayer, error)
	join = func() (voicePlayer, error) {
		return fakePlayer{onDisconnect: func() {}, onPlay: func(path string) error {
			if path == "a" {
				hb.playOrQueue("g", "vc", track{"b", "b"}, join)
				hb.playOrQueue("g", "vc", track{"c", "c"}, join)
				hb.playOrQueue("g", "other", track{"a", "a"}, join)
			}
			if path == "c" {
				return errors.New("failed")
			}
			return nil
		}}, nil
	}
	hb.playOrQueue("g", "vc", track{"a", "a"}, join)
	a, err := hb.guildStore.Activity(t.Context())
	require.NoError(t, err)
	require.Equal(t, 2, a.Songs.Total)
	require.Equal(t, 1, a.Songs.Dropped)
	require.Equal(t, 1, a.Songs.Failures)
	for id, want := range map[string]int{"a": 1, "b": 1, "c": 0} {
		var count int
		require.NoError(t, hb.db.QueryRow("SELECT PlayCount FROM User WHERE UID=?", id).Scan(&count))
		require.Equal(t, want, count)
	}
}

func TestPlaybackQueue(t *testing.T) {
	var pb playback

	require.Equal(t, startPlayback, pb.enqueue(botChannel, "first.dca"), "an idle guild starts playing")
	require.Equal(t, queued, pb.enqueue(botChannel, "second.dca"))
	require.Equal(t, busy, pb.enqueue(otherChannel, "other.dca"), "one channel at a time")

	track, ok := pb.take()
	require.True(t, ok)
	assert.Equal(t, "first.dca", track.path)

	track, ok = pb.take()
	require.True(t, ok, "more tracks remain")
	assert.Equal(t, "second.dca", track.path)

	_, ok = pb.take()
	assert.False(t, ok)

	// The player is now leaving the channel; the guild stays claimed.
	assert.Equal(t, queued, pb.enqueue(botChannel, "late.dca"), "a join while leaving waits for the player")
	assert.Equal(t, busy, pb.enqueue(otherChannel, "other.dca"), "no second player starts while leaving")
	require.True(t, pb.finish(), "the player rejoins for songs queued while leaving")
	playing, channel, queue := pb.state()
	assert.True(t, playing)
	assert.Equal(t, botChannel, channel)
	assert.Equal(t, []string{"late.dca"}, queue)

	track, ok = pb.take()
	require.True(t, ok)
	require.Equal(t, "late.dca", track.path)
	require.False(t, pb.finish(), "nothing left: the guild becomes idle")
	playing, channel, queue = pb.state()
	assert.False(t, playing)
	assert.Empty(t, channel)
	assert.Empty(t, queue)

	assert.Equal(t, startPlayback, pb.enqueue(otherChannel, "other.dca"), "an idle guild can play in any channel")
	pb.take()
	require.False(t, pb.finish())
	assert.Equal(t, startPlayback, pb.enqueue(botChannel, "again.dca"), "finish frees the guild")
}

func TestPlaybackConcurrentEnqueue(t *testing.T) {
	var pb playback
	const callers = 50
	results := make(chan enqueueResult, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() { results <- pb.enqueue(botChannel, fmt.Sprintf("song-%d.dca", i)) })
	}
	wg.Wait()
	close(results)

	starts := 0
	for r := range results {
		if r == startPlayback {
			starts++
		}
	}
	assert.Equal(t, 1, starts, "exactly one caller becomes the player")
	_, _, queue := pb.state()
	assert.Len(t, queue, callers)
}

func TestStreamAudio(t *testing.T) {
	hb := &HypeBot{}

	t.Run("sends every frame in order", func(t *testing.T) {
		vc := &discordgo.VoiceConnection{OpusSend: make(chan []byte, 3)}
		frames := dcaFrames(t, []byte("one"), []byte("two"), []byte("three"))

		require.NoError(t, hb.streamAudio(vc, dca.NewDecoder(frames)))
		close(vc.OpusSend)
		var got []string
		for f := range vc.OpusSend {
			got = append(got, string(f))
		}
		assert.Equal(t, []string{"one", "two", "three"}, got)
	})

	t.Run("stops at a truncated frame", func(t *testing.T) {
		vc := &discordgo.VoiceConnection{OpusSend: make(chan []byte, 2)}
		frames := dcaFrames(t, []byte("one"))
		require.NoError(t, binary.Write(frames, binary.LittleEndian, int16(10)))
		frames.WriteString("tw") // header promises 10 bytes, file ends after 2

		require.ErrorContains(t, hb.streamAudio(vc, dca.NewDecoder(frames)), "decode error")
		require.Len(t, vc.OpusSend, 1, "the partial frame is not sent")
		assert.Equal(t, []byte("one"), <-vc.OpusSend)
	})
}

func TestStreamAudioStopsOnClosedConnection(t *testing.T) {
	closed := func() chan []byte { c := make(chan []byte); close(c); return c }
	deadCh := make(chan struct{})
	close(deadCh)

	for _, tt := range []struct {
		name string
		vc   *discordgo.VoiceConnection
	}{
		// discordgo marks the connection dead, then closes OpusSend 100ms later.
		{"connection marked dead", &discordgo.VoiceConnection{OpusSend: make(chan []byte), Dead: deadCh}},
		{"send channel already closed", &discordgo.VoiceConnection{OpusSend: closed(), Dead: deadCh}},
		{"send channel closed before dead is observed", &discordgo.VoiceConnection{OpusSend: closed(), Dead: make(chan struct{})}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var err error
			require.NotPanics(t, func() {
				err = (&HypeBot{}).streamAudio(tt.vc, dca.NewDecoder(dcaFrames(t, []byte("one"), []byte("two"))))
			})
			assert.ErrorIs(t, err, errVoiceClosed)
		})
	}
}

func TestPlayQueueSkipsBadTracks(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.dca")
	unplayable := filepath.Join(dir, "unplayable.dca")
	require.NoError(t, os.WriteFile(unplayable, nil, 0o600))

	hb := newVoiceTestBot(t)
	pb := hb.guilds.playback("bad-tracks")
	var attempted []string
	hb.queueTrack("bad-tracks", botChannel, missing, func() (voicePlayer, error) {
		if len(attempted) == 0 {
			require.Equal(t, queued, pb.enqueue(botChannel, unplayable))
		}
		// An offline join returns a connection without a working socket.
		vc, err := hb.s.ChannelVoiceJoin(t.Context(), "bad-tracks", botChannel, false, false)
		require.Error(t, err)
		require.NotNil(t, vc)
		return fakePlayer{
			onPlay: func(path string) error {
				attempted = append(attempted, path)
				return hb.playTrack(vc, path)
			},
			onDisconnect: func() {
				playing, channel, _ := pb.state()
				assert.True(t, playing, "the guild stays claimed through disconnect")
				assert.Equal(t, botChannel, channel)
				leaveVoice(vc)
			},
		}, nil
	})
	assert.Equal(t, []string{missing, unplayable}, attempted)
	playing, _, queue := pb.state()
	assert.Empty(t, queue)
	assert.False(t, playing, "after leaving, the guild is freed")
}

func TestSetThemesongReplacesPreviousFile(t *testing.T) {
	store := testutils.NewStore(t)
	hb := &HypeBot{db: store.DB(), userStore: user.NewUserStore(store)}
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.dca"), filepath.Join(dir, "second.dca")
	require.NoError(t, os.WriteFile(first, nil, 0o600))
	require.NoError(t, os.WriteFile(second, nil, 0o600))

	assert.Equal(t, "Added themesong ✅", hb.setThemesong(first, testGuild, "user-a"))
	assert.Equal(t, "Updated themesong ✅", hb.setThemesong(second, testGuild, "user-a"))

	path, ok := hb.userStore.GetThemesong(testGuild, "user-a")
	require.True(t, ok)
	assert.Equal(t, second, path)
	assert.NoFileExists(t, first, "the replaced song is deleted from disk")
	assert.FileExists(t, second)

	assert.Equal(t, "Removed themesong ❌", hb.removeThemesong(testGuild, "user-a"))
	_, ok = hb.userStore.GetThemesong(testGuild, "user-a")
	assert.False(t, ok)
}
