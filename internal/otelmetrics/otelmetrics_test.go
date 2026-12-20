package otelmetrics

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/linsomniac/apt-cacher-ultra/internal/config"
	"github.com/linsomniac/apt-cacher-ultra/internal/metrics"
)

func TestStartWithReaderExportsRegistryMetrics(t *testing.T) {
	reg := metrics.NewRegistry()
	c := metrics.NewCounterIn(reg, "acu_test_requests_total", "test counter", "outcome")
	g := metrics.NewGaugeIn(reg, "acu_test_inflight", "test gauge")
	h := metrics.NewHistogramIn(reg, "acu_test_duration_seconds", "test hist", []float64{0.1, 1.0}, "host")

	c.Add(3, "hit")
	g.Set(7)
	h.Observe(0.05, "deb.debian.org")

	reader := sdkmetric.NewManualReader()
	cfg := config.OtelConfig{
		Enabled:     true,
		Endpoint:    "127.0.0.1:4317",
		Insecure:    true,
		Interval:    config.Duration{Duration: time.Second},
		ServiceName: "apt-cacher-ultra-test",
	}

	refreshed := false
	exp, err := StartWithReader(context.Background(), cfg, reg, reader, "test-ver", "test-host", func(context.Context) {
		refreshed = true
	}, nil)
	if err != nil {
		t.Fatalf("StartWithReader: %v", err)
	}
	defer func() { _ = exp.Shutdown(context.Background()) }()

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if !refreshed {
		t.Fatal("expected refresh callback to be invoked on Collect")
	}

	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, want := range []string{
		"acu_test_requests_total",
		"acu_test_inflight",
		"acu_test_duration_seconds_bucket",
		"acu_test_duration_seconds_sum",
		"acu_test_duration_seconds_count",
	} {
		if !seen[want] {
			t.Errorf("missing exported metric %q; seen=%v", want, seen)
		}
	}
}
