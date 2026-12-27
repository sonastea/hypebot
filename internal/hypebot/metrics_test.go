package hypebot

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sonastea/hypebot/internal/telemetry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	prom "go.opentelemetry.io/otel/exporters/prometheus"
	sdk "go.opentelemetry.io/otel/sdk/metric"
)

func instrument(t *testing.T, hb *HypeBot) func() string {
	t.Helper()
	reg := prometheus.NewRegistry()
	reader, err := prom.New(prom.WithRegisterer(reg), prom.WithoutScopeInfo())
	require.NoError(t, err)
	provider := sdk.NewMeterProvider(sdk.WithReader(reader))
	t.Cleanup(func() { require.NoError(t, provider.Shutdown(context.Background())) })
	hb.metrics = telemetry.NewMetrics(provider.Meter("test"))
	if hb.guilds != nil {
		hb.guilds.metrics = hb.metrics
	}
	handler := promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
	return func() string {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
}

func TestQueueMetrics(t *testing.T) {
	hb := testBot(t)
	scrape := instrument(t, hb)
	id := "private-guild"
	require.NoError(t, hb.guildStore.Add(id))
	hb.guilds.add(id)
	hb.queueTrack(id, "private-channel", "private-path", func() (voicePlayer, error) {
		return fakePlayer{onDisconnect: func() {}, onPlay: func(string) error {
			hb.queueTrack(id, "private-channel", "pending", nil)
			hb.queueTrack(id, "other", "dropped", nil)
			body := scrape()
			require.Contains(t, body, "hypebot_queue_depth 1")
			require.Contains(t, body, "hypebot_voice_connections 1")
			hb.guilds.remove(id)
			return nil
		}}, nil
	})
	hb.guilds.add(id)
	_, err := hb.db.Exec("DROP TABLE DailyGuildStats")
	require.NoError(t, err)
	hb.queueTrack(id, "private-channel", "private-path", func() (voicePlayer, error) { return nil, context.DeadlineExceeded })
	body := scrape()
	for _, want := range []string{
		"hypebot_queue_depth 0", "hypebot_voice_connections 0",
		"hypebot_queue_wait_seconds_count 2", "hypebot_voice_join_duration_seconds_count 2",
		"hypebot_voice_leave_duration_seconds_count 1",
		`hypebot_playbacks_total{outcome="played"} 1`,
		`hypebot_playbacks_total{outcome="failed"} 1`,
		`hypebot_playbacks_total{outcome="dropped"} 1`,
		`hypebot_voice_sessions_total{operation="join",result="timeout"} 1`,
		`hypebot_stats_write_errors_total{operation="activity"} 1`,
	} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "private-")
}

func TestDownloadMetrics(t *testing.T) {
	useFakeYtdlp(t)
	t.Setenv("FAKE_YTDLP_SIMULATE_STDOUT", "True|NA\n")
	hb := newDownloadBot()
	scrape := instrument(t, hb)
	hb.downloadSem <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, err := hb.downloadVideo(testVideoURL, "0", "1")
		done <- err
	}()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Contains(c, scrape(), "hypebot_downloads_waiting 1")
	}, time.Second, time.Millisecond)
	<-hb.downloadSem
	require.Error(t, <-done)
	body := scrape()
	require.Contains(t, body, "hypebot_downloads_active 0")
	require.Contains(t, body, "hypebot_downloads_waiting 0")
	require.Contains(t, body, `hypebot_downloads_total{result="validation"} 1`)
	require.Contains(t, body, "hypebot_download_duration_seconds_count 1")
	require.NotContains(t, body, testVideoURL)
}
