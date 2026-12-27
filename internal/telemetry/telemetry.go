// Package telemetry owns HypeBot's private metric pipeline. It never changes
// the process-wide OTel provider or Prometheus registry.
package telemetry

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/sonastea/hypebot/internal/datastore/guild"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	prom "go.opentelemetry.io/otel/exporters/prometheus"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

type Pipeline struct {
	Metrics  *Metrics
	provider *sdk.MeterProvider
	server   *http.Server
	cancel   context.CancelFunc
	done     chan struct{}
}

type ActivitySource func(context.Context) (guild.Activity, error)

func Start(activity ActivitySource) (*Pipeline, error) {
	exporters := os.Getenv("OTEL_METRICS_EXPORTER")
	if exporters == "" || exporters == "none" || strings.EqualFold(os.Getenv("OTEL_SDK_DISABLED"), "true") {
		return nil, nil
	}
	var scrape, push bool
	for name := range strings.SplitSeq(exporters, ",") {
		switch strings.TrimSpace(name) {
		case "prometheus":
			scrape = true
		case "otlp":
			push = true
		default:
			return nil, errors.New("expected OTEL_METRICS_EXPORTER=prometheus, otlp, prometheus,otlp or none")
		}
	}
	if push {
		endpoint := os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")
		if endpoint == "" {
			endpoint = os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
		}
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			return nil, errors.New("OTLP metrics require an explicit HTTP(S) endpoint without userinfo")
		}
	}

	p := &Pipeline{done: make(chan struct{})}
	opts := []sdk.Option{sdk.WithResource(resource.NewSchemaless(attribute.String("service.name", "hypebot")))}
	var listener net.Listener
	if scrape {
		reg := prometheus.NewRegistry()
		reader, err := prom.New(prom.WithRegisterer(reg), prom.WithoutScopeInfo(), prom.WithoutTargetInfo())
		if err != nil {
			return nil, err
		}
		opts = append(opts, sdk.WithReader(reader))
		addr := os.Getenv("HYPEBOT_METRICS_ADDR")
		if addr == "" {
			addr = "127.0.0.1:9464"
		}
		listener, err = net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{MaxRequestsInFlight: 2}))
		p.server = &http.Server{Addr: listener.Addr().String(), Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: time.Minute}
	}
	if push {
		exporter, err := otlpmetrichttp.New(context.Background())
		if err != nil {
			if listener != nil {
				listener.Close()
			}
			return nil, err
		}
		opts = append(opts, sdk.WithReader(sdk.NewPeriodicReader(exporter)))
	}
	p.provider = sdk.NewMeterProvider(opts...)
	p.Metrics = NewMetrics(p.provider.Meter("github.com/sonastea/hypebot"))
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	go func() {
		defer close(p.done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			p.Metrics.refresh(ctx, activity)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	if listener != nil {
		go func() {
			if err := p.server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
				log.Printf("metrics listener: %v", err)
			}
		}()
	}
	return p, nil
}

func (p *Pipeline) Stop() {
	if p == nil {
		return
	}
	p.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if p.server != nil {
		if err := p.server.Shutdown(ctx); err != nil {
			p.server.Close()
		}
	}
	select {
	case <-p.done:
	case <-ctx.Done():
	}
	if err := p.provider.Shutdown(ctx); err != nil {
		log.Printf("shutting down metrics: %v", err)
	}
}
