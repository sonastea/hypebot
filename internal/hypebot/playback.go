package hypebot

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/sonastea/hypebot/internal/telemetry"
)

// voiceTimeout bounds how long joining or leaving a voice channel may take.
const voiceTimeout = 10 * time.Second

// enqueueResult tells the caller of playback.enqueueTrack what to do next.
type enqueueResult int

const (
	// startPlayback means the caller claimed the guild and must join the
	// channel and play the queue.
	startPlayback enqueueResult = iota
	// queued means the song will be played by the guild's current player.
	queued
	// busy means the guild is playing in another channel; the song is dropped.
	busy
)

// playback is one guild's themesong queue. A guild plays in one voice channel
// at a time; the goroutine that receives startPlayback from enqueueTrack is the
// only player until finish reports the queue is empty after disconnecting.
//
// All methods are safe for concurrent use. They never block on I/O, so the
// lock is only held for in-memory bookkeeping.
type playback struct {
	mu        sync.Mutex
	playing   bool
	channelID string
	queue     []queuedTrack
	metrics   *telemetry.Metrics
}

type track struct{ path, userID string }
type queuedTrack struct {
	track
	enqueued time.Time
}

func (p *playback) enqueueTrack(channelID string, song track) enqueueResult {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.playing && p.channelID != channelID {
		return busy
	}
	p.queue = append(p.queue, queuedTrack{song, time.Now()})
	p.metrics.Queue(1)
	if p.playing {
		return queued
	}

	p.playing = true
	p.channelID = channelID
	return startPlayback
}

// take claims the next song before starting any I/O. A guild removal can
// then discard pending songs without touching the one already in progress.
func (p *playback) take() (song track, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.queue) == 0 {
		return track{}, false
	}
	p.metrics.Dequeue(p.queue[0].enqueued)
	song, p.queue = p.queue[0].track, p.queue[1:]
	return song, true
}

// finish is called by the player after it has left the voice channel. If
// songs were queued while it was leaving, the guild stays claimed and finish
// reports true so the player rejoins and plays them; otherwise the guild
// becomes idle.
func (p *playback) finish() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.queue) > 0 {
		return true
	}
	p.playing = false
	p.channelID = ""
	p.queue = nil
	return false
}

// state returns a snapshot of the playback state.
func (p *playback) state() (playing bool, channelID string, queue []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, song := range p.queue {
		queue = append(queue, song.path)
	}
	return p.playing, p.channelID, queue
}

// guilds tracks the guilds the bot is a member of and each guild's playback.
// Membership and playback are tracked separately: a voice event can need a
// guild's playback before the bot has processed joining that guild.
type guilds struct {
	metrics *telemetry.Metrics
	mu      sync.Mutex
	members map[string]bool
	players map[string]*playback
}

func newGuilds() *guilds {
	return &guilds{
		members: make(map[string]bool),
		players: make(map[string]*playback),
	}
}

// add records membership of a guild, reporting whether it is new.
func (g *guilds) add(guildID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.members[guildID] {
		return false
	}
	g.members[guildID] = true
	return true
}

// remove forgets a guild's membership, reporting whether the bot was a member.
// The guild's playback is kept: a player may still own it, and replacing it
// would let a second player start in the same guild if the bot is re-added.
func (g *guilds) remove(guildID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.removeLocked(guildID)
}

func (g *guilds) reconcile(ids map[string]bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id := range g.members {
		if !ids[id] {
			g.removeLocked(id)
		}
	}
	for id := range g.players {
		if _, known := g.members[id]; !known && !ids[id] {
			g.removeLocked(id)
		}
	}
	for id := range ids {
		g.members[id] = true
	}
}

func (g *guilds) removeLocked(guildID string) bool {
	wasMember := g.members[guildID]
	// Distinguish a removed guild from one whose first GuildCreate is pending.
	g.members[guildID] = false
	if p := g.players[guildID]; p != nil {
		p.mu.Lock()
		p.metrics.Queue(-len(p.queue))
		p.queue = nil
		p.mu.Unlock()
	}
	return wasMember
}

// has reports whether the bot is a member of a guild.
func (g *guilds) has(guildID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.members[guildID]
}

// playback returns the guild's playback, creating it on first use.
func (g *guilds) playback(guildID string) *playback {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.playbackLocked(guildID)
}

func (g *guilds) playbackLocked(guildID string) *playback {
	p, ok := g.players[guildID]
	if !ok {
		p = &playback{metrics: g.metrics}
		g.players[guildID] = p
	}
	return p
}

type voicePlayer interface {
	play(path string) error
	disconnect() error
}

func (hb *HypeBot) playOrQueue(guildID, channelID string, song track, join func() (voicePlayer, error)) {
	g := hb.guilds
	g.mu.Lock()
	if member, known := g.members[guildID]; known && !member {
		g.mu.Unlock()
		return
	}
	pb := g.playbackLocked(guildID)
	result := pb.enqueueTrack(channelID, song)
	g.mu.Unlock()
	if result == busy {
		hb.record(guildID, song, guild.Dropped)
	}
	if result != startPlayback {
		return
	}

	// Stay claimed through disconnect. A failed join costs only its own
	// track, including when more arrivals raced with the connection attempt.
	for {
		var player voicePlayer
		connected := false
		for {
			track, ok := pb.take()
			if !ok {
				break
			}
			var err error
			if player == nil {
				start := time.Now()
				player, err = join()
				hb.metrics.Voice("join", start, err)
				if err == nil {
					connected = true
					hb.metrics.Connections(1)
				}
			}
			if err == nil {
				err = player.play(track.path)
			}
			if err != nil {
				hb.record(guildID, track, guild.Failed)
				log.Printf("playback failed (%T)", err)
				break
			}
			hb.record(guildID, track, guild.Played)
		}
		if player != nil {
			start := time.Now()
			err := player.disconnect()
			hb.metrics.Voice("leave", start, err)
			if connected {
				hb.metrics.Connections(-1)
			}
		}
		if !pb.finish() {
			return
		}
	}
}

func (hb *HypeBot) record(id string, song track, outcome guild.Outcome) {
	hb.metrics.Playback(outcome)
	if err := hb.guildStore.Record(id, song.userID, outcome, time.Now()); err != nil {
		hb.metrics.WriteError("activity")
		log.Printf("recording playback: %v", err)
	}
}

// leaveAckTimeout bounds how long leaveVoice keeps waiting for Discord to
// acknowledge a leave after voiceTimeout has passed.
const leaveAckTimeout = time.Minute

// leaveVoice disconnects from a voice channel. The caller must keep the guild
// claimed until it returns: discordgo applies a leave acknowledgment to
// whichever connection the guild has when it arrives, so an acknowledgment
// arriving after a new join would kill the new connection.
//
// If the acknowledgment is slow, leaveVoice keeps waiting up to
// leaveAckTimeout. If it never arrives, or the leave could not be sent, the
// connection is killed locally so discordgo forgets it.
func leaveVoice(vc *discordgo.VoiceConnection) error {
	ctx, cancel := context.WithTimeout(context.Background(), voiceTimeout)
	err := vc.Disconnect(ctx)
	cancel()
	if err == nil {
		return nil
	}

	if errors.Is(err, context.DeadlineExceeded) {
		select {
		case <-vc.DeadChannel(): // acknowledged late
			return err // Still exceeded the initial deadline.
		case <-time.After(leaveAckTimeout):
		}
	}

	log.Printf("failed to leave voice channel cleanly, dropping the connection: %v", err)
	vc.Kill()
	return err
}
