package obs

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
)

var durationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Metrics is a small registry that writes the Prometheus text format. A nil
// *Metrics ignores everything.
type Metrics struct {
	mu       sync.Mutex
	help     map[string]string
	counters map[string]map[string]float64
	hists    map[string]*histogram
	gauges   map[string]func() float64
}

type histogram struct {
	counts []uint64
	count  uint64
	sum    float64
}

// NewMetrics returns an empty registry.
func NewMetrics() *Metrics {
	return &Metrics{
		help: map[string]string{}, counters: map[string]map[string]float64{},
		hists: map[string]*histogram{}, gauges: map[string]func() float64{},
	}
}

// Add increases a counter. labels are name, value pairs; values must come
// from a small fixed set.
func (m *Metrics) Add(name, help string, n float64, labels ...string) {
	if m == nil {
		return
	}
	var b strings.Builder
	for i := 0; i+1 < len(labels); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", labels[i], labels[i+1])
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.help[name] = help
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][b.String()] += n
}

// Observe records a duration in seconds.
func (m *Metrics) Observe(name, help string, seconds float64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.help[name] = help
	h := m.hists[name]
	if h == nil {
		h = &histogram{counts: make([]uint64, len(durationBuckets))}
		m.hists[name] = h
	}
	for i, le := range durationBuckets {
		if seconds <= le {
			h.counts[i]++
		}
	}
	h.count++
	h.sum += seconds
}

// Gauge registers a value that is read on every scrape.
func (m *Metrics) Gauge(name, help string, f func() float64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.help[name], m.gauges[name] = help, f
}

// Write writes all metrics in a stable order.
func (m *Metrics) Write(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(m.help)) {
		head := func(kind string) {
			_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, m.help[name], name, kind)
		}
		if c, ok := m.counters[name]; ok {
			head("counter")
			for _, labels := range slices.Sorted(maps.Keys(c)) {
				if labels == "" {
					_, _ = fmt.Fprintf(w, "%s %g\n", name, c[labels])
				} else {
					_, _ = fmt.Fprintf(w, "%s{%s} %g\n", name, labels, c[labels])
				}
			}
		}
		if h, ok := m.hists[name]; ok {
			head("histogram")
			for i, le := range durationBuckets {
				_, _ = fmt.Fprintf(w, "%s_bucket{le=\"%g\"} %d\n", name, le, h.counts[i])
			}
			_, _ = fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n", name, h.count, name, h.sum, name, h.count)
		}
		if g, ok := m.gauges[name]; ok {
			head("gauge")
			_, _ = fmt.Fprintf(w, "%s %g\n", name, g())
		}
	}
}
