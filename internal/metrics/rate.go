package metrics

import (
	"sync"
	"time"
)

// Rate menghitung laju kejadian per detik memakai sliding window.
//
// Satu slot per detik; slot yang lebih tua dari window dikosongkan saat ada
// penulisan/pembacaan baru, jadi laju otomatis turun ke nol ketika worker
// berhenti bekerja (tidak perlu timer latar belakang).
type Rate struct {
	mu    sync.Mutex
	slots []uint64
	last  int64 // detik unix slot terbaru, -1 bila belum ada data
}

// NewRate membuat penghitung laju dengan window tertentu (default 60 detik).
func NewRate(window time.Duration) *Rate {
	n := int(window / time.Second)
	if n <= 0 {
		n = 60
	}
	return &Rate{slots: make([]uint64, n), last: -1}
}

// Add menambah n kejadian pada detik sekarang.
func (r *Rate) Add(n uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	sec := time.Now().Unix()
	r.advance(sec)
	r.slots[int(sec%int64(len(r.slots)))] += n
}

// PerSecond mengembalikan rata-rata kejadian per detik selama window.
func (r *Rate) PerSecond() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.advance(time.Now().Unix())
	var sum uint64
	for _, v := range r.slots {
		sum += v
	}
	return float64(sum) / float64(len(r.slots))
}

// advance mengosongkan slot yang keluar dari window. Harus dipanggil dengan
// lock dipegang.
func (r *Rate) advance(sec int64) {
	if r.last < 0 {
		r.last = sec
		return
	}
	if sec <= r.last {
		return
	}
	gap := sec - r.last
	if gap >= int64(len(r.slots)) {
		for i := range r.slots {
			r.slots[i] = 0
		}
	} else {
		for s := r.last + 1; s <= sec; s++ {
			r.slots[int(s%int64(len(r.slots)))] = 0
		}
	}
	r.last = sec
}
