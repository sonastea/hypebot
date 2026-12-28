package hypebot

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/stretchr/testify/require"
)

func TestGatewayHealthy(t *testing.T) {
	for name, tc := range map[string]struct {
		ready bool
		age   time.Duration
		want  bool
	}{
		"connected":        {true, 45 * time.Second, true},
		"disconnected":     {false, time.Second, false},
		"stale connection": {true, 2 * time.Minute, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := &discordgo.Session{DataReady: tc.ready, LastHeartbeatAck: time.Now().Add(-tc.age)}
			require.Equal(t, tc.want, gatewayHealthy(s))
		})
	}
}

func TestUptimePusherConfig(t *testing.T) {
	t.Setenv("UPTIME_KUMA_PUSH_URL", "")
	p, err := newUptimePusher(nil)
	require.NoError(t, err)
	require.Nil(t, p)

	t.Setenv("UPTIME_KUMA_PUSH_URL", "http://kuma.test/api/push/secret")
	_, err = newUptimePusher(nil)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "secret")
}

func TestUptimePusher(t *testing.T) {
	var requests int
	accept := true
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		if !accept {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"ok":false}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)

	healthy := false
	t.Setenv("UPTIME_KUMA_PUSH_URL", srv.URL+"/api/push/secret")
	p, err := newUptimePusher(func() bool { return healthy })
	require.NoError(t, err)
	p.client.Transport = srv.Client().Transport
	ctx := context.Background()

	p.tick(ctx)
	require.Zero(t, requests, "an offline bot must not report itself up")

	healthy = true
	p.tick(ctx)
	p.tick(ctx)
	require.Equal(t, 2, requests)
	require.Empty(t, logs.String(), "successful pushes must not be logged")

	accept = false
	p.tick(ctx)
	p.tick(ctx)
	accept = true
	p.tick(ctx)
	p.tick(ctx)
	require.Equal(t, 1, strings.Count(logs.String(), "push failed"))
	require.Equal(t, 1, strings.Count(logs.String(), "push recovered"))

	srv.Close()
	p.tick(ctx)
	require.Equal(t, 2, strings.Count(logs.String(), "push failed"))
	require.NotContains(t, logs.String(), "secret")
}
