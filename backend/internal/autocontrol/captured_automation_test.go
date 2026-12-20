package autocontrol

import (
	"fmt"
	"testing"
	"time"
)

func TestProtocolReservationSurvivesFailureAndSeparatesAccounts(t *testing.T) {
	s := newWelfareFixture(t, func(string, map[string]any) (any, error) { return nil, fmt.Errorf("unexpected remote action") })
	for _, id := range []int64{1, 2} {
		ok, e := s.reserveProtocol(t.Context(), id, coffeeNativeKey, "story-1")
		if e != nil || !ok {
			t.Fatalf("reserve %d: %v %v", id, ok, e)
		}
		s.finishProtocol(t.Context(), id, coffeeNativeKey, "story-1", fmt.Errorf("lost response"))
		ok, e = s.reserveProtocol(t.Context(), id, coffeeNativeKey, "story-1")
		if e != nil || ok {
			t.Fatalf("uncertain write retried: %v %v", ok, e)
		}
		ok, e = s.reserveProtocol(t.Context(), id, coffeeNativeKey, "story-2")
		if e != nil || !ok {
			t.Fatalf("next story blocked: %v %v", ok, e)
		}
	}
}

func TestContinuousWelfareResumesAfterSuccess(t *testing.T) {
	now := time.Now()
	for _, key := range []string{careNativeKey, coffeeNativeKey, bagSelfShareKey, bagFriendShareKey} {
		item := WelfareItem{Key: key, Enabled: true, Available: true, Status: "claimed", LastRunAt: now.Add(-2 * time.Minute).Format(time.RFC3339)}
		if !item.due(now) {
			t.Fatalf("continuous task %s stopped after success", key)
		}
		item.LastRunAt = now.Format(time.RFC3339)
		if item.due(now) {
			t.Fatal("continuous task bypassed interval")
		}
		item.Enabled = false
		if item.due(now.Add(5 * time.Minute)) {
			t.Fatal("disabled task ran")
		}
	}
}
