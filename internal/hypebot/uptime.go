package hypebot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/bwmarrin/discordgo"
)

const (
	uptimePushInterval = time.Minute
	// Discord asks for a heartbeat about every 41 seconds. Allow one missed
	// acknowledgement; discordgo itself waits for five before reconnecting.
	maxHeartbeatAge = 100 * time.Second
)

// gatewayHealthy reports whether Discord recently acknowledged this session.
func gatewayHealthy(s *discordgo.Session) bool {
	s.RLock()
	defer s.RUnlock()
	return s.DataReady && time.Since(s.LastHeartbeatAck) < maxHeartbeatAge
}

// uptimePusher tells an Uptime Kuma push monitor that the bot is online. It
// stays silent while Discord is unreachable, so Kuma reports the bot down.
type uptimePusher struct {
	url     string
	client  *http.Client
	healthy func() bool
	failing bool
}

// newUptimePusher returns nil when UPTIME_KUMA_PUSH_URL is unset.
func newUptimePusher(healthy func() bool) (*uptimePusher, error) {
	raw := os.Getenv("UPTIME_KUMA_PUSH_URL")
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		// The URL contains the push token; never include it in an error.
		return nil, errors.New("UPTIME_KUMA_PUSH_URL must be an https URL")
	}
	return &uptimePusher{
		url:     raw,
		healthy: healthy,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (p *uptimePusher) run(ctx context.Context) {
	ticker := time.NewTicker(uptimePushInterval)
	defer ticker.Stop()
	for {
		p.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// tick logs only when delivery starts failing or recovers.
func (p *uptimePusher) tick(ctx context.Context) {
	if !p.healthy() {
		return
	}
	ok := p.push(ctx)
	if ctx.Err() != nil || ok == !p.failing {
		return
	}
	p.failing = !ok
	if ok {
		log.Println("Uptime Kuma push recovered")
	} else {
		log.Println("Uptime Kuma push failed")
	}
}

// push discards error details because they can include the secret URL.
func (p *uptimePusher) push(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return false
	}
	res, err := p.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var body struct {
		OK bool `json:"ok"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
	return err == nil && res.StatusCode == http.StatusOK && body.OK
}
