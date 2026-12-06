package git

import (
	"slices"
	"testing"
	"time"
)

func TestBucketByDay(t *testing.T) {
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	stamps := []time.Time{
		now.Add(-time.Hour),      // today, 08:00
		now.Add(-8 * time.Hour),  // today, 01:00
		now.Add(-10 * time.Hour), // yesterday, 23:00
		now.AddDate(0, 0, -3),    // 3 days ago
		now.AddDate(0, 0, -4),    // outside a 4-day window
		now.AddDate(0, 0, 2),     // future: dropped
	}
	got := bucketByDay(stamps, now, 4)
	if want := []int{1, 0, 1, 2}; !slices.Equal(got, want) {
		t.Errorf("bucketByDay = %v, want %v", got, want)
	}
}
