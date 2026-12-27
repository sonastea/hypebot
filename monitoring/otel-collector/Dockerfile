FROM otel/opentelemetry-collector-contrib:0.167.0 AS collector
FROM debian:trixie-slim
# Match the host journal format. Only journalctl runs, never systemd.
RUN apt-get update && apt-get install -y --no-install-recommends systemd ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=collector /otelcol-contrib /otelcol-contrib
ENTRYPOINT ["/otelcol-contrib"]
CMD ["--config=/etc/otelcol/config.yaml"]
