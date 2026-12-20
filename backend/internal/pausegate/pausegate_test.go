package pausegate

import (
	"testing"
	"time"

	"qq-pet/backend/internal/timeutil"
)

func TestNormalizeClock(t *testing.T) {
	for _, tc := range []struct{ in, fallback, want string }{
		{"", "01:30", "01:30"},
		{"1:30", "06:30", "01:30"},
		{" 23:59 ", "06:30", "23:59"},
		{"24:00", "06:30", "06:30"},
		{"bad", "01:30", "01:30"},
	} {
		if got := NormalizeClock(tc.in, tc.fallback); got != tc.want {
			t.Errorf("NormalizeClock(%q,%q)=%q want %q", tc.in, tc.fallback, got, tc.want)
		}
	}
}

func TestRemainingAcrossWindowBoundaries(t *testing.T) {
	at := func(hour, minute int) time.Time {
		return time.Date(2026, 12, 16, hour, minute, 0, 0, timeutil.Beijing)
	}
	 
	if wait, paused := Remaining(true, "01:30", "06:30", at(1, 29)); paused || wait != 0 {
		t.Fatalf("01:29 should not pause: %v %v", wait, paused)
	}
	if wait, paused := Remaining(true, "01:30", "06:30", at(1, 30)); !paused || wait != 5*time.Hour {
		t.Fatalf("01:30 should pause 5h: %v %v", wait, paused)
	}
	if wait, paused := Remaining(true, "01:30", "06:30", at(6, 29)); !paused || wait != time.Minute {
		t.Fatalf("06:29 should pause 1m: %v %v", wait, paused)
	}
	if wait, paused := Remaining(true, "01:30", "06:30", at(6, 30)); paused || wait != 0 {
		t.Fatalf("06:30 should resume: %v %v", wait, paused)
	}
	 
	if wait, paused := Remaining(true, "23:00", "02:00", at(23, 30)); !paused || wait != 150*time.Minute {
		t.Fatalf("23:30 cross-midnight should pause 2h30m: %v %v", wait, paused)
	}
	if wait, paused := Remaining(true, "23:00", "02:00", at(1, 0)); !paused || wait != time.Hour {
		t.Fatalf("01:00 cross-midnight should pause 1h: %v %v", wait, paused)
	}
	if wait, paused := Remaining(true, "23:00", "02:00", at(2, 0)); paused || wait != 0 {
		t.Fatalf("02:00 should resume: %v %v", wait, paused)
	}
	 
	if _, paused := Remaining(true, "01:30", "01:30", at(1, 30)); paused {
		t.Fatal("equal start/end must be empty window")
	}
	if _, paused := Remaining(false, "01:30", "06:30", at(2, 0)); paused {
		t.Fatal("disabled pause must not pause")
	}
	 
	if wait, paused := Remaining(true, "bad", "bad", at(2, 0)); !paused || wait != 270*time.Minute {
		t.Fatalf("invalid clock should fall back to default window: %v %v", wait, paused)
	}
}

func TestNormalizeRanges(t *testing.T) {
	if NormalizeTaskGapSeconds(-1) != 0 || NormalizeTaskGapSeconds(0) != 0 || NormalizeTaskGapSeconds(10) != 10 || NormalizeTaskGapSeconds(99999) != 3600 {
		t.Fatal("task gap normalization mismatch")
	}
	if NormalizeSettleWaitSeconds(-1) != 0 || NormalizeSettleWaitSeconds(5) != 5 || NormalizeSettleWaitSeconds(999) != 300 {
		t.Fatal("settle wait normalization mismatch")
	}
}
