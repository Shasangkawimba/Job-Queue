// Package metrics adalah exporter format Prometheus kecil tanpa dependency luar.
//
// Yang dibutuhkan proyek ini hanya counter, satu histogram, dan beberapa gauge,
// jadi ~250 baris sudah cukup: go.mod tetap ringan dan format outputnya bisa
// diuji langsung tanpa menjalankan server.
package metrics

import (
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type kind string

const (
	kindCounter   kind = "counter"
	kindGauge     kind = "gauge"
	kindHistogram kind = "histogram"
)

// metric adalah satu keluarga metrik yang bisa menulis dirinya ke format
// exposition Prometheus.
type metric interface {
	Name() string
	Help() string
	kind() kind
	write(w *strings.Builder)
}

// Registry menampung semua metrik satu proses.
type Registry struct {
	mu      sync.RWMutex
	byName  map[string]metric
	metrics []metric
}

// NewRegistry membuat registry kosong.
func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]metric)}
}

// register mendaftarkan metrik. Registrasi bersifat idempoten: nama yang sama
// mengembalikan metrik lama, sehingga handler yang dibuat ulang (mis. di test)
// tidak memicu panic duplikat.
func (r *Registry) register(m metric) metric {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.byName[m.Name()]; ok {
		return existing
	}
	r.byName[m.Name()] = m
	r.metrics = append(r.metrics, m)
	return m
}

// Counter mendaftarkan counter baru (hanya bisa naik).
func (r *Registry) Counter(name, help string) *Counter {
	return r.register(&Counter{name: name, help: help}).(*Counter)
}

// Histogram mendaftarkan histogram baru. Buckets kosong memakai DefaultBuckets.
func (r *Registry) Histogram(name, help string, buckets []float64) *Histogram {
	if len(buckets) == 0 {
		buckets = DefaultBuckets
	}
	sorted := make([]float64, len(buckets))
	copy(sorted, buckets)
	sort.Float64s(sorted)
	return r.register(&Histogram{
		name:    name,
		help:    help,
		buckets: sorted,
		counts:  make([]uint64, len(sorted)),
	}).(*Histogram)
}

// GaugeFunc mendaftarkan gauge yang nilainya dihitung saat scrape. Nama yang
// sama boleh didaftarkan beberapa kali dengan label berbeda (mis. satu seri per
// status), semuanya tetap satu keluarga metrik.
func (r *Registry) GaugeFunc(name, help string, labels map[string]string, fn func() float64) *GaugeFunc {
	g := r.register(&GaugeFunc{name: name, help: help}).(*GaugeFunc)
	g.add(labels, fn)
	return g
}

// Text merender seluruh metrik dengan format teks Prometheus.
func (r *Registry) Text() string {
	r.mu.RLock()
	ms := make([]metric, len(r.metrics))
	copy(ms, r.metrics)
	r.mu.RUnlock()

	var b strings.Builder
	for _, m := range ms {
		b.WriteString("# HELP ")
		b.WriteString(m.Name())
		b.WriteString(" ")
		b.WriteString(escapeHelp(m.Help()))
		b.WriteString("\n# TYPE ")
		b.WriteString(m.Name())
		b.WriteString(" ")
		b.WriteString(string(m.kind()))
		b.WriteString("\n")
		m.write(&b)
	}
	return b.String()
}

// Handler mengembalikan handler HTTP untuk endpoint /metrics.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := r.Text()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	})
}

// Counter adalah metrik yang hanya bertambah.
type Counter struct {
	name, help string

	mu    sync.Mutex
	value float64
}

func (c *Counter) Name() string { return c.name }
func (c *Counter) Help() string { return c.help }
func (c *Counter) kind() kind   { return kindCounter }

// Inc menambah 1.
func (c *Counter) Inc() { c.Add(1) }

// Add menambah sejumlah nilai.
func (c *Counter) Add(v float64) {
	c.mu.Lock()
	c.value += v
	c.mu.Unlock()
}

// Value mengembalikan nilai sekarang.
func (c *Counter) Value() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value
}

func (c *Counter) write(w *strings.Builder) {
	w.WriteString(sample(c.name, nil, c.Value()))
}

// DefaultBuckets dipakai histogram durasi klaim: 0,5 ms sampai 5 detik.
var DefaultBuckets = []float64{0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

// Histogram mengelompokkan observasi ke bucket.
type Histogram struct {
	name, help string
	buckets    []float64

	mu     sync.Mutex
	counts []uint64
	count  uint64
	sum    float64
}

func (h *Histogram) Name() string { return h.name }
func (h *Histogram) Help() string { return h.help }
func (h *Histogram) kind() kind   { return kindHistogram }

// Observe mencatat satu nilai.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, b := range h.buckets {
		if v <= b {
			h.counts[i]++
			break
		}
	}
	h.count++
	h.sum += v
}

// Count mengembalikan jumlah observasi.
func (h *Histogram) Count() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// Quantile menaksir kuantil (0..1) dari isi bucket.
//
// Prometheus sendiri menghitung kuantil di sisi query, tapi dashboard butuh
// angka siap pakai. Nilainya interpolasi linear di dalam bucket, jadi cukup
// akurat untuk memantau latensi klaim dan tidak pernah melebihi bucket terakhir.
func (h *Histogram) Quantile(q float64) float64 {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.count == 0 || len(h.buckets) == 0 {
		return 0
	}
	if q <= 0 {
		q = 0
	}
	if q > 1 {
		q = 1
	}
	target := q * float64(h.count)

	var cum uint64
	for i, upper := range h.buckets {
		cum += h.counts[i]
		if float64(cum) < target || h.counts[i] == 0 {
			continue
		}
		lower := 0.0
		if i > 0 {
			lower = h.buckets[i-1]
		}
		before := float64(cum - h.counts[i])
		frac := (target - before) / float64(h.counts[i])
		return lower + frac*(upper-lower)
	}
	// Semua observasi di atas bucket tertinggi: laporkan batas atasnya.
	return h.buckets[len(h.buckets)-1]
}

func (h *Histogram) write(w *strings.Builder) {
	h.mu.Lock()
	defer h.mu.Unlock()

	var cum uint64
	for i, upper := range h.buckets {
		cum += h.counts[i]
		w.WriteString(sample(h.name+"_bucket", map[string]string{"le": formatFloat(upper)}, float64(cum)))
	}
	w.WriteString(sample(h.name+"_bucket", map[string]string{"le": "+Inf"}, float64(h.count)))
	w.WriteString(sample(h.name+"_sum", nil, h.sum))
	w.WriteString(sample(h.name+"_count", nil, float64(h.count)))
}

// GaugeFunc adalah keluarga gauge yang nilainya diambil saat scrape.
type GaugeFunc struct {
	name, help string

	mu      sync.Mutex
	entries map[string]*gaugeEntry
	order   []string
}

type gaugeEntry struct {
	labels map[string]string
	fn     func() float64
}

func (g *GaugeFunc) Name() string { return g.name }
func (g *GaugeFunc) Help() string { return g.help }
func (g *GaugeFunc) kind() kind   { return kindGauge }

// add mendaftarkan satu seri. Label yang sama menimpa seri lama, sehingga
// registrasi ulang (mis. handler dibuat dua kali) tidak menghasilkan baris
// duplikat.
func (g *GaugeFunc) add(labels map[string]string, fn func() float64) {
	key := labelsKey(labels)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.entries == nil {
		g.entries = make(map[string]*gaugeEntry)
	}
	if _, exists := g.entries[key]; !exists {
		g.order = append(g.order, key)
	}
	g.entries[key] = &gaugeEntry{labels: labels, fn: fn}
}

func (g *GaugeFunc) write(w *strings.Builder) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, key := range g.order {
		e := g.entries[key]
		w.WriteString(sample(g.name, e.labels, e.fn()))
	}
}

// labelsKey menghasilkan kunci stabil untuk sekumpulan label.
func labelsKey(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(labels[k])
		b.WriteString("\x00")
	}
	return b.String()
}

// sample merender satu baris sampel: name{k="v"} 1.5
func sample(name string, labels map[string]string, v float64) string {
	var b strings.Builder
	b.WriteString(name)
	if len(labels) > 0 {
		keys := make([]string, 0, len(labels))
		for k := range labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("{")
		for i, k := range keys {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(k)
			b.WriteString(`="`)
			b.WriteString(escapeLabel(labels[k]))
			b.WriteString(`"`)
		}
		b.WriteString("}")
	}
	b.WriteString(" ")
	b.WriteString(formatFloat(v))
	b.WriteString("\n")
	return b.String()
}

func formatFloat(v float64) string {
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	if math.IsNaN(v) {
		return "NaN"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func escapeLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return v
}

func escapeHelp(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	return strings.ReplaceAll(v, "\n", `\n`)
}
