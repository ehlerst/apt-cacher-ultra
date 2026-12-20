// Package otelmetrics exports metrics.Registry snapshots over OpenTelemetry
// OTLP/gRPC using the OpenTelemetry Go SDK.
package otelmetrics

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	otelmetric "go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/linsomniac/apt-cacher-ultra/internal/config"
	"github.com/linsomniac/apt-cacher-ultra/internal/metrics"
)

// Exporter owns the OpenTelemetry MeterProvider and periodic OTLP reader.
type Exporter struct {
	mp     *sdkmetric.MeterProvider
	logger *slog.Logger
}

// Start initializes an OTLP/gRPC periodic metric exporter for reg.
// refresh, when non-nil, is invoked before each snapshot so lazy gauges
// (process/DB stats) are up to date.
func Start(
	ctx context.Context,
	cfg config.OtelConfig,
	reg *metrics.Registry,
	version string,
	instance string,
	refresh func(context.Context),
	logger *slog.Logger,
) (*Exporter, error) {
	opts := make([]otlpmetricgrpc.Option, 0, 2)
	ep := strings.TrimSpace(cfg.Endpoint)
	if strings.Contains(ep, "://") {
		opts = append(opts, otlpmetricgrpc.WithEndpointURL(ep))
	} else {
		opts = append(opts, otlpmetricgrpc.WithEndpoint(ep))
	}
	if cfg.Insecure {
		opts = append(opts, otlpmetricgrpc.WithInsecure())
	}

	exp, err := otlpmetricgrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create otlp metric exporter: %w", err)
	}

	reader := sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(cfg.Interval.Duration))
	return StartWithReader(ctx, cfg, reg, reader, version, instance, refresh, logger)
}

// StartWithReader wires reg to a caller-supplied sdkmetric.Reader (used by
// Start in production and ManualReader in unit tests).
func StartWithReader(
	ctx context.Context,
	cfg config.OtelConfig,
	reg *metrics.Registry,
	reader sdkmetric.Reader,
	version string,
	instance string,
	refresh func(context.Context),
	logger *slog.Logger,
) (*Exporter, error) {
	if logger == nil {
		logger = slog.Default()
	}
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = "apt-cacher-ultra"
	}
	if instance == "" {
		if host, err := os.Hostname(); err == nil {
			instance = host
		}
	}

	resAttrs := []attribute.KeyValue{
		attribute.String("service.name", serviceName),
	}
	if version != "" {
		resAttrs = append(resAttrs, attribute.String("service.version", version))
	}
	if instance != "" {
		resAttrs = append(resAttrs, attribute.String("service.instance.id", instance))
	}
	res := resource.NewSchemaless(resAttrs...)

	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(reader),
		sdkmetric.WithResource(res),
	)
	meter := mp.Meter("github.com/linsomniac/apt-cacher-ultra")

	if err := registerRegistryCallback(meter, reg, refresh); err != nil {
		_ = mp.Shutdown(ctx)
		return nil, err
	}

	logger.Info("otel_metrics_started",
		"endpoint", cfg.Endpoint,
		"insecure", cfg.Insecure,
		"interval", cfg.Interval.Duration.String(),
		"service_name", serviceName)

	return &Exporter{mp: mp, logger: logger}, nil
}

// Shutdown flushes pending metrics and stops the MeterProvider.
func (e *Exporter) Shutdown(ctx context.Context) error {
	if e == nil || e.mp == nil {
		return nil
	}
	return e.mp.Shutdown(ctx)
}

type boundInstruments struct {
	counters map[string]otelmetric.Float64ObservableCounter
	gauges   map[string]otelmetric.Float64ObservableGauge
	all      []otelmetric.Observable
}

func registerRegistryCallback(meter otelmetric.Meter, reg *metrics.Registry, refresh func(context.Context)) error {
	insts := &boundInstruments{
		counters: map[string]otelmetric.Float64ObservableCounter{},
		gauges:   map[string]otelmetric.Float64ObservableGauge{},
	}

	for _, m := range reg.Snapshot() {
		switch m.Kind {
		case metrics.KindCounter:
			c, err := meter.Float64ObservableCounter(m.Name, otelmetric.WithDescription(m.Help))
			if err != nil {
				return fmt.Errorf("register counter %s: %w", m.Name, err)
			}
			insts.counters[m.Name] = c
			insts.all = append(insts.all, c)
		case metrics.KindGauge:
			g, err := meter.Float64ObservableGauge(m.Name, otelmetric.WithDescription(m.Help))
			if err != nil {
				return fmt.Errorf("register gauge %s: %w", m.Name, err)
			}
			insts.gauges[m.Name] = g
			insts.all = append(insts.all, g)
		case metrics.KindHistogram:
			for _, suffix := range []string{"_bucket", "_sum", "_count"} {
				name := m.Name + suffix
				c, err := meter.Float64ObservableCounter(name, otelmetric.WithDescription(m.Help))
				if err != nil {
					return fmt.Errorf("register histogram %s: %w", name, err)
				}
				insts.counters[name] = c
				insts.all = append(insts.all, c)
			}
		}
	}

	var mu sync.Mutex
	_, err := meter.RegisterCallback(func(ctx context.Context, obs otelmetric.Observer) error {
		mu.Lock()
		defer mu.Unlock()
		if refresh != nil {
			refresh(ctx)
		}
		for _, m := range reg.Snapshot() {
			switch m.Kind {
			case metrics.KindCounter:
				c := insts.counters[m.Name]
				if c == nil {
					continue
				}
				for _, s := range m.Samples {
					obs.ObserveFloat64(c, s.Val, otelmetric.WithAttributes(buildAttrs(m.Labels, s.Values)...))
				}
			case metrics.KindGauge:
				g := insts.gauges[m.Name]
				if g == nil {
					continue
				}
				for _, s := range m.Samples {
					obs.ObserveFloat64(g, s.Val, otelmetric.WithAttributes(buildAttrs(m.Labels, s.Values)...))
				}
			case metrics.KindHistogram:
				cb := insts.counters[m.Name+"_bucket"]
				cs := insts.counters[m.Name+"_sum"]
				cc := insts.counters[m.Name+"_count"]
				for _, s := range m.Samples {
					base := buildAttrs(m.Labels, s.Values)
					if cs != nil {
						obs.ObserveFloat64(cs, s.Sum, otelmetric.WithAttributes(base...))
					}
					if cc != nil {
						obs.ObserveFloat64(cc, float64(s.Count), otelmetric.WithAttributes(base...))
					}
					if cb != nil {
						for _, b := range s.Buckets {
							le := "+Inf"
							if !math.IsInf(b.UpperBound, 1) {
								le = fmt.Sprintf("%g", b.UpperBound)
							}
							bAttrs := make([]attribute.KeyValue, 0, len(base)+1)
							bAttrs = append(bAttrs, base...)
							bAttrs = append(bAttrs, attribute.String("le", le))
							obs.ObserveFloat64(cb, float64(b.Count), otelmetric.WithAttributes(bAttrs...))
						}
					}
				}
			}
		}
		return nil
	}, insts.all...)
	if err != nil {
		return fmt.Errorf("register otel callback: %w", err)
	}
	return nil
}

func buildAttrs(keys, vals []string) []attribute.KeyValue {
	if len(keys) == 0 {
		return nil
	}
	attrs := make([]attribute.KeyValue, 0, len(keys))
	for i, k := range keys {
		if i < len(vals) {
			attrs = append(attrs, attribute.String(k, vals[i]))
		}
	}
	return attrs
}
