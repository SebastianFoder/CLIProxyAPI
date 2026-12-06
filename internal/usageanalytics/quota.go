package usageanalytics

import (
	"fmt"
	"sort"
	"time"

	"github.com/MoeForge/moego/json"
	"go.etcd.io/bbolt"
)

const QuotaSnapshotInterval = 15 * time.Minute
const quotaRetention = 7 * 24 * time.Hour

var quotaSnapshotBucket = []byte("quota-snapshots-v1")

// QuotaSample records the remaining percentage in an account window.
type QuotaSample struct {
	AtMS      int64   `json:"at_ms"`
	Remaining float64 `json:"remaining"`
	ResetAtMS *int64  `json:"reset_at_ms"`
}

// QuotaSeries contains recent readings for one credential's current window type.
type QuotaSeries struct {
	Provider    string        `json:"provider"`
	PeriodHours float64       `json:"period_hours"`
	Samples     []QuotaSample `json:"samples"`
}

// QuotaReading pairs a snapshot with the management credential index.
type QuotaReading struct {
	AuthIndex   string
	Provider    string
	PeriodHours float64
	Sample      QuotaSample
}

// SaveQuotaReadings retains seven days of readings and coalesces samples within a scheduled slot.
func (s *Store) SaveQuotaReadings(now time.Time, readings []QuotaReading) error {
	if len(readings) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	db, errOpen := s.database()
	if errOpen != nil {
		return errOpen
	}
	cutoff := now.Add(-quotaRetention).UnixMilli()
	slot := QuotaSnapshotInterval.Milliseconds()
	return db.Update(func(tx *bbolt.Tx) error {
		bucket, errBucket := tx.CreateBucketIfNotExists(quotaSnapshotBucket)
		if errBucket != nil {
			return errBucket
		}
		var expired [][]byte
		errScan := bucket.ForEach(func(key, raw []byte) error {
			var series QuotaSeries
			if errDecode := json.Unmarshal(raw, &series); errDecode != nil {
				return fmt.Errorf("decode quota history: %w", errDecode)
			}
			if len(series.Samples) == 0 || series.Samples[len(series.Samples)-1].AtMS < cutoff {
				expired = append(expired, append([]byte(nil), key...))
			}
			return nil
		})
		if errScan != nil {
			return errScan
		}
		for _, key := range expired {
			if errDelete := bucket.Delete(key); errDelete != nil {
				return errDelete
			}
		}
		for _, reading := range readings {
			key := []byte(reading.AuthIndex)
			var series QuotaSeries
			if raw := bucket.Get(key); raw != nil {
				if errDecode := json.Unmarshal(raw, &series); errDecode != nil {
					return fmt.Errorf("decode quota history: %w", errDecode)
				}
			}
			if series.Provider != reading.Provider || series.PeriodHours != reading.PeriodHours {
				series = QuotaSeries{Provider: reading.Provider, PeriodHours: reading.PeriodHours}
			}
			first := sort.Search(len(series.Samples), func(i int) bool {
				return series.Samples[i].AtMS >= cutoff
			})
			series.Samples = series.Samples[first:]
			last := len(series.Samples) - 1
			if last >= 0 && series.Samples[last].AtMS > reading.Sample.AtMS {
				continue
			}
			if last >= 0 && series.Samples[last].AtMS/slot == reading.Sample.AtMS/slot {
				series.Samples[last] = reading.Sample
			} else {
				series.Samples = append(series.Samples, reading.Sample)
			}
			data, errEncode := json.Marshal(series)
			if errEncode != nil {
				return errEncode
			}
			if errPut := bucket.Put(key, data); errPut != nil {
				return errPut
			}
		}
		return nil
	})
}

// QuotaHistory returns the current persisted readings keyed by credential index.
func (s *Store) QuotaHistory(now time.Time) (map[string]QuotaSeries, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, errOpen := s.database()
	if errOpen != nil {
		return nil, errOpen
	}
	cutoff := now.Add(-quotaRetention).UnixMilli()
	history := make(map[string]QuotaSeries)
	errView := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(quotaSnapshotBucket)
		if bucket == nil {
			return nil
		}
		return bucket.ForEach(func(key, raw []byte) error {
			var series QuotaSeries
			if errDecode := json.Unmarshal(raw, &series); errDecode != nil {
				return fmt.Errorf("decode quota history: %w", errDecode)
			}
			first := sort.Search(len(series.Samples), func(i int) bool {
				return series.Samples[i].AtMS >= cutoff
			})
			if first < len(series.Samples) {
				series.Samples = series.Samples[first:]
				history[string(key)] = series
			}
			return nil
		})
	})
	return history, errView
}
