package telemetry

import (
	"context"
	"errors"
	"log"
	"sync/atomic"
	"time"

	"github.com/sonastea/hypebot/internal/datastore/guild"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// A nil *Metrics disables recording, including for bots constructed in tests.
type Metrics struct {
	playbacks, sessions, downloads, gateway, writes metric.Int64Counter
	joinTime, leaveTime, queueWait, downloadTime    metric.Float64Histogram
	depth, connections, waiting, active             metric.Int64UpDownCounter
	last                                            atomic.Pointer[snapshot]
}

type snapshot struct {
	guild.Activity
	at int64
}

var outcomes = [...]string{guild.Played: "played", guild.Failed: "failed", guild.Dropped: "dropped"}

func NewMetrics(m metric.Meter) *Metrics {
	v := new(Metrics)
	// Instrument names and options are all static and checked by scrape tests.
	v.playbacks, _ = m.Int64Counter("hypebot.playbacks")
	v.sessions, _ = m.Int64Counter("hypebot.voice.sessions")
	v.downloads, _ = m.Int64Counter("hypebot.downloads")
	v.gateway, _ = m.Int64Counter("hypebot.gateway.events")
	v.writes, _ = m.Int64Counter("hypebot.stats.write.errors")
	// Establish a baseline before the first event, especially for rare errors.
	ctx := context.Background()
	for _, name := range outcomes {
		v.playbacks.Add(ctx, 0, label("outcome", name))
	}
	for _, operation := range []string{"join", "leave"} {
		for _, result := range []string{"ok", "timeout", "error"} {
			v.sessions.Add(ctx, 0, voiceLabels(operation, result))
		}
	}
	for _, result := range []string{"ok", "validation", "fetch", "encode"} {
		v.downloads.Add(ctx, 0, label("result", result))
	}
	for _, kind := range []string{"ready", "resumed", "disconnect"} {
		v.gateway.Add(ctx, 0, label("kind", kind))
	}
	for _, operation := range []string{"user", "membership", "reconcile", "activity", "themesong"} {
		v.writes.Add(ctx, 0, label("operation", operation))
	}
	v.depth, _ = m.Int64UpDownCounter("hypebot.queue.depth")
	v.connections, _ = m.Int64UpDownCounter("hypebot.voice.connections")
	v.waiting, _ = m.Int64UpDownCounter("hypebot.downloads.waiting")
	v.active, _ = m.Int64UpDownCounter("hypebot.downloads.active")
	for _, counter := range []metric.Int64UpDownCounter{v.depth, v.connections, v.waiting, v.active} {
		counter.Add(context.Background(), 0)
	}
	buckets := []float64{.1, .25, .5, 1, 2, 5, 10, 15, 30}
	long := append(buckets, 60, 90, 120)
	hist := func(name string, bounds []float64) metric.Float64Histogram {
		h, _ := m.Float64Histogram(name, metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(bounds...))
		return h
	}
	v.joinTime = hist("hypebot.voice.join.duration", buckets)
	v.leaveTime = hist("hypebot.voice.leave.duration", long)
	v.queueWait = hist("hypebot.queue.wait", long)
	v.downloadTime = hist("hypebot.download.duration", long)
	v.observeActivity(m)
	return v
}

func label(key, value string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String(key, value))
}

func (v *Metrics) Playback(outcome guild.Outcome) {
	if v != nil {
		v.playbacks.Add(context.Background(), 1, label("outcome", outcomes[outcome]))
	}
}

func (v *Metrics) Gateway(kind string) {
	if v != nil {
		v.gateway.Add(context.Background(), 1, label("kind", kind))
	}
}

func (v *Metrics) WriteError(operation string) {
	if v != nil {
		v.writes.Add(context.Background(), 1, label("operation", operation))
	}
}

func (v *Metrics) Queue(delta int) {
	if v != nil {
		v.depth.Add(context.Background(), int64(delta))
	}
}

func (v *Metrics) Dequeue(enqueued time.Time) {
	if v != nil {
		v.Queue(-1)
		v.queueWait.Record(context.Background(), time.Since(enqueued).Seconds())
	}
}

func voiceLabels(operation, result string) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String("operation", operation), attribute.String("result", result))
}

func (v *Metrics) Voice(operation string, started time.Time, err error) {
	if v == nil {
		return
	}
	result := "ok"
	if errors.Is(err, context.DeadlineExceeded) {
		result = "timeout"
	} else if err != nil {
		result = "error"
	}
	ctx := context.Background()
	duration := v.joinTime
	if operation == "leave" {
		duration = v.leaveTime
	}
	duration.Record(ctx, time.Since(started).Seconds())
	v.sessions.Add(ctx, 1, voiceLabels(operation, result))
}

func (v *Metrics) Connections(delta int64) {
	if v != nil {
		v.connections.Add(context.Background(), delta)
	}
}

func (v *Metrics) Waiting(delta int64) {
	if v != nil {
		v.waiting.Add(context.Background(), delta)
	}
}

func (v *Metrics) DownloadStarted() {
	if v != nil {
		v.Waiting(-1)
		v.active.Add(context.Background(), 1)
	}
}

func (v *Metrics) DownloadFinished(result string, started time.Time) {
	if v != nil {
		ctx := context.Background()
		v.active.Add(ctx, -1)
		v.downloads.Add(ctx, 1, label("result", result))
		v.downloadTime.Record(ctx, time.Since(started).Seconds())
	}
}

func (v *Metrics) refresh(parent context.Context, activity ActivitySource) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	a, err := activity(ctx)
	if err != nil {
		if parent.Err() == nil {
			log.Printf("refreshing activity metrics: %v", err)
		}
		return
	}
	v.last.Store(&snapshot{a, time.Now().Unix()})
}

func (v *Metrics) observeActivity(m metric.Meter) {
	guilds, _ := m.Int64ObservableGauge("hypebot.guilds")
	active, _ := m.Int64ObservableGauge("hypebot.active.guilds")
	users, _ := m.Int64ObservableGauge("hypebot.users")
	songs, _ := m.Int64ObservableGauge("hypebot.themesongs")
	// SQLite totals survive process restarts. Keep them separate from the
	// process counters so dashboards can show exact totals across export gaps.
	today, _ := m.Int64ObservableGauge("hypebot.stats.plays.today", metric.WithDescription("Successful plays since midnight UTC"))
	lifetime, _ := m.Int64ObservableGauge("hypebot.stats.playbacks.lifetime", metric.WithDescription("Playback outcomes since SQLite activity tracking began"))
	success, _ := m.Int64ObservableGauge("hypebot.stats.last.success", metric.WithUnit("s"))
	_, _ = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		a := v.last.Load()
		if a == nil {
			o.ObserveInt64(success, 0)
			return nil
		}
		o.ObserveInt64(success, a.at)
		o.ObserveInt64(guilds, int64(a.Servers.Installed), label("state", "installed"))
		o.ObserveInt64(guilds, int64(a.Servers.Configured), label("state", "configured"))
		o.ObserveInt64(guilds, int64(a.Servers.Total), label("state", "total"))
		o.ObserveInt64(guilds, int64(a.Servers.Removed), label("state", "removed"))
		o.ObserveInt64(active, int64(a.Servers.Day), label("window", "24h"))
		o.ObserveInt64(active, int64(a.Servers.Week), label("window", "7d"))
		o.ObserveInt64(active, int64(a.Servers.Month), label("window", "30d"))
		o.ObserveInt64(users, int64(a.Users.Recorded), label("kind", "recorded"))
		o.ObserveInt64(users, int64(a.Users.Unique), label("kind", "unique"))
		o.ObserveInt64(users, int64(a.Users.Configured), label("kind", "configured"))
		o.ObserveInt64(songs, int64(a.Songs.Configured))
		o.ObserveInt64(today, int64(a.Songs.Today))
		o.ObserveInt64(lifetime, int64(a.Songs.Total), label("outcome", outcomes[guild.Played]))
		o.ObserveInt64(lifetime, int64(a.Songs.Failures), label("outcome", outcomes[guild.Failed]))
		o.ObserveInt64(lifetime, int64(a.Songs.Dropped), label("outcome", outcomes[guild.Dropped]))
		return nil
	}, guilds, active, users, songs, today, lifetime, success)
}
