package usageanalytics

import (
	"testing"
	"time"
)

func TestQuotaHistoryPersistsAndCoalescesReadings(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	save := func(at time.Time, remaining float64) {
		t.Helper()
		if errSave := store.SaveQuotaReadings(at, []QuotaReading{{
			AuthIndex: "test-index", Provider: "claude", PeriodHours: 168,
			Sample: QuotaSample{AtMS: at.UnixMilli(), Remaining: remaining},
		}}); errSave != nil {
			t.Fatal(errSave)
		}
	}
	save(now.Add(-quotaRetention-time.Hour), 90)
	save(now, 70)
	save(now.Add(time.Minute), 65)
	save(now.Add(QuotaSnapshotInterval), 62)
	if errClose := store.Close(); errClose != nil {
		t.Fatal(errClose)
	}
	reopened := NewStore(dir)
	t.Cleanup(func() {
		if errClose := reopened.Close(); errClose != nil {
			t.Error(errClose)
		}
	})
	history, errRead := reopened.QuotaHistory(now.Add(QuotaSnapshotInterval))
	if errRead != nil {
		t.Fatal(errRead)
	}
	series := history["test-index"]
	if series.Provider != "claude" || series.PeriodHours != 168 || len(series.Samples) != 2 ||
		series.Samples[0].Remaining != 65 || series.Samples[1].Remaining != 62 {
		t.Fatalf("unexpected saved quota history: %+v", series)
	}
}
