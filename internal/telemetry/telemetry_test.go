package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sonastea/hypebot/internal/datastore/guild"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configure(t *testing.T, exporters string) {
	t.Helper()
	t.Setenv("OTEL_SDK_DISABLED", "false")
	t.Setenv("OTEL_METRICS_EXPORTER", exporters)
	t.Setenv("HYPEBOT_METRICS_ADDR", "127.0.0.1:0")
	t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
}

func TestDisabledAndInvalid(t *testing.T) {
	for _, name := range []string{"", "none", "unknown", "otlp"} {
		configure(t, name)
		p, err := Start(nil)
		require.Nil(t, p)
		require.Equal(t, name == "unknown" || name == "otlp", err != nil)
		p.Stop()
	}
}

func TestScrapeDuringBlockedRefresh(t *testing.T) {
	configure(t, "prometheus")
	blocked := make(chan struct{})
	p, err := Start(func(ctx context.Context) (guild.Activity, error) {
		close(blocked)
		<-ctx.Done()
		return guild.Activity{}, ctx.Err()
	})
	require.NoError(t, err)
	defer p.Stop()
	<-blocked
	scrape := func() string {
		client := http.Client{Timeout: time.Second}
		resp, err := client.Get("http://" + p.server.Addr + "/metrics")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
		b, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(b)
	}
	p.Metrics.Gateway("ready")
	p.Metrics.Voice("leave", time.Now(), errors.New("sensitive data"))
	body := scrape()
	require.Contains(t, body, "hypebot_stats_last_success_seconds 0")
	require.NotContains(t, body, "hypebot_guilds")
	require.NotContains(t, body, "hypebot_stats_playbacks_lifetime")
	require.NotContains(t, body, "hypebot_stats_plays_today")
	require.Contains(t, body, `hypebot_gateway_events_total{kind="ready"} 1`)
	require.Contains(t, body, `hypebot_voice_sessions_total{operation="leave",result="error"} 1`)
	require.NotContains(t, body, "sensitive data")
	p.Metrics.refresh(t.Context(), func(context.Context) (guild.Activity, error) {
		var a guild.Activity
		a.Servers.Installed, a.Servers.Week, a.Users.Unique, a.Songs.Configured = 7, 3, 5, 8
		a.Songs.Today, a.Songs.Total, a.Songs.Failures, a.Songs.Dropped = 4, 32, 2, 1
		return a, nil
	})
	p.Metrics.refresh(t.Context(), func(context.Context) (guild.Activity, error) {
		return guild.Activity{}, errors.New("unavailable")
	})
	body = scrape()
	require.Contains(t, body, `hypebot_guilds{state="installed"} 7`)
	require.Contains(t, body, `hypebot_active_guilds{window="7d"} 3`)
	require.Contains(t, body, `hypebot_users{kind="unique"} 5`)
	require.Contains(t, body, "hypebot_themesongs 8")
	require.Contains(t, body, "hypebot_stats_plays_today 4")
	require.Contains(t, body, `hypebot_stats_playbacks_lifetime{outcome="played"} 32`)
	require.Contains(t, body, `hypebot_stats_playbacks_lifetime{outcome="failed"} 2`)
	require.Contains(t, body, `hypebot_stats_playbacks_lifetime{outcome="dropped"} 1`)
	require.Regexp(t, `hypebot_stats_last_success_seconds [1-9]`, body)
}

func TestOTLPFlush(t *testing.T) {
	for _, mode := range []string{"otlp", "prometheus,otlp"} {
		t.Run(mode, func(t *testing.T) {
			configure(t, mode)
			received := make(chan struct{}, 1)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/v1/metrics", r.URL.Path)
				assert.Equal(t, "application/x-protobuf", r.Header.Get("Content-Type"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Contains(t, string(body), "service.name")
				assert.Contains(t, string(body), "hypebot.playbacks")
				w.Header().Set("Content-Type", "application/x-protobuf")
				received <- struct{}{}
			}))
			defer s.Close()
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", s.URL)
			p, err := Start(func(context.Context) (guild.Activity, error) { return guild.Activity{}, nil })
			require.NoError(t, err)
			assert.Equal(t, mode == "otlp", p.server == nil)
			p.Metrics.Playback(guild.Played)
			p.Stop()
			require.Len(t, received, 1)
		})
	}
}
