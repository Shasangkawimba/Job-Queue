package metrics

import (
	"context"

	"github.com/Shasangkawimba/Job-Queue/internal/store"
)

// StoreQueueSource membaca isi antrean dari database untuk gauge /metrics.
// Satu tempat ini dipakai API dan worker supaya keduanya melaporkan angka yang
// sama untuk tabel yang sama.
func StoreQueueSource(st *store.Store) QueueSource {
	return func(ctx context.Context) (QueueSnapshot, error) {
		snap, err := st.Stats(ctx)
		if err != nil {
			return QueueSnapshot{}, err
		}
		q := QueueSnapshot{
			Pending: snap.Pending,
			Running: snap.Running,
			Done:    snap.Done,
			Dead:    snap.Dead,
		}
		if snap.OldestPendingAge != nil {
			q.OldestPendingSeconds = *snap.OldestPendingAge
		}
		return q, nil
	}
}
