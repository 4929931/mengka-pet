package mokant

import "testing"

// Explicit opt-in via CAPTURE_LIVE_DB/QQ. Only reads panels; never claims or sends.
func TestWelfareDiagnosticsLiveReadOnly(t *testing.T) {
	c, _, ctx, qq, _, petID := capturedLiveClient(t)
	t.Run("christmas", func(t *testing.T) {
		state, err := c.GetChristmasPanel(ctx, qq)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("checkin=%t share=%d", state.CheckinClaimed, state.ShareState)
	})
	t.Run("free_milk", func(t *testing.T) {
		state, err := c.GetFreeMilkState(ctx, qq, petID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("claimed=%t eligible=%t", state.Claimed, state.Eligible)
	})
	t.Run("ad_milk", func(t *testing.T) {
		state, err := c.GetAdMilkState(ctx, qq, petID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("claimed=%t eligible=%t", state.Claimed, state.Eligible)
	})
	t.Run("daily_share", func(t *testing.T) {
		state, err := c.GetDailySharePanel(ctx, qq)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("button=%d", state.ButtonStatus)
	})
}
