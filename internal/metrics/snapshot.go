package metrics

import (
	"math"
	"sort"
)

// Kind identifies the metric type in a Snapshot.
type Kind uint8

const (
	KindCounter Kind = iota + 1
	KindGauge
	KindHistogram
)

// BucketSample holds one cumulative histogram bucket count.
type BucketSample struct {
	UpperBound float64 // +Inf for the final bucket
	Count      uint64
}

// SeriesSample holds a single label-value tuple and its current values.
type SeriesSample struct {
	Values  []string
	Val     float64        // Used for Counter and Gauge.
	Buckets []BucketSample // Used for Histogram.
	Sum     float64        // Used for Histogram.
	Count   uint64         // Used for Histogram.
}

// MetricSnapshot is a point-in-time copy of one registered metric.
type MetricSnapshot struct {
	Kind    Kind
	Name    string
	Help    string
	Labels  []string
	Samples []SeriesSample
}

// Snapshot returns a consistent point-in-time copy of all registered
// metrics in registration order.
func (r *Registry) Snapshot() []MetricSnapshot {
	r.mu.RLock()
	list := make([]metric, len(r.metrics))
	copy(list, r.metrics)
	r.mu.RUnlock()

	out := make([]MetricSnapshot, 0, len(list))
	for _, m := range list {
		switch v := m.(type) {
		case *Counter:
			out = append(out, v.snapshot())
		case *Gauge:
			out = append(out, v.snapshot())
		case *Histogram:
			out = append(out, v.snapshot())
		}
	}
	return out
}

func (c *Counter) snapshot() MetricSnapshot {
	c.mu.Lock()
	keys := make([]string, 0, len(c.series))
	for k := range c.series {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	samples := make([]SeriesSample, 0, len(keys))
	for _, k := range keys {
		s := c.series[k]
		samples = append(samples, SeriesSample{
			Values: append([]string(nil), s.values...),
			Val:    s.val,
		})
	}
	c.mu.Unlock()
	return MetricSnapshot{
		Kind:    KindCounter,
		Name:    c.name,
		Help:    c.help,
		Labels:  append([]string(nil), c.labels...),
		Samples: samples,
	}
}

func (g *Gauge) snapshot() MetricSnapshot {
	g.mu.Lock()
	keys := make([]string, 0, len(g.series))
	for k := range g.series {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	samples := make([]SeriesSample, 0, len(keys))
	for _, k := range keys {
		s := g.series[k]
		samples = append(samples, SeriesSample{
			Values: append([]string(nil), s.values...),
			Val:    s.val,
		})
	}
	g.mu.Unlock()
	return MetricSnapshot{
		Kind:    KindGauge,
		Name:    g.name,
		Help:    g.help,
		Labels:  append([]string(nil), g.labels...),
		Samples: samples,
	}
}

func (h *Histogram) snapshot() MetricSnapshot {
	h.mu.Lock()
	keys := make([]string, 0, len(h.series))
	for k := range h.series {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	samples := make([]SeriesSample, 0, len(keys))
	for _, k := range keys {
		s := h.series[k]
		buckets := make([]BucketSample, len(h.buckets)+1)
		var cum uint64
		for i, b := range h.buckets {
			cum += s.counts[i]
			buckets[i] = BucketSample{UpperBound: b, Count: cum}
		}
		cum += s.counts[len(h.buckets)]
		buckets[len(h.buckets)] = BucketSample{UpperBound: math.Inf(1), Count: cum}
		samples = append(samples, SeriesSample{
			Values:  append([]string(nil), s.values...),
			Buckets: buckets,
			Sum:     s.sum,
			Count:   s.obsCount,
		})
	}
	h.mu.Unlock()
	return MetricSnapshot{
		Kind:    KindHistogram,
		Name:    h.name,
		Help:    h.help,
		Labels:  append([]string(nil), h.labels...),
		Samples: samples,
	}
}
