package autocontrol

import (
	"context"
	"encoding/hex"
	"fmt"
	"testing"

	"qq-pet/backend/internal/friendlibrary"
)

func TestSparkSyncUsesRankFlagsOnceDailyWithoutAddingFriends(t *testing.T) {
	calls := 0
	s := newFriendCareFixture(t, 2, func(action string, req map[string]any) (any, error) {
		if action != "send_packet" || req["cmd"] != "OidbSvcTrpcTcp.0x985d_0" {
			return nil, fmt.Errorf("unexpected %s", action)
		}
		calls++
		var body []byte
		for _, qq := range []string{"20001", "20003"} {
			pet := append(shareTestText(5, qq), shareTestText(8, "pet-"+qq)...)
			entry := append(shareTestText(1, string(pet)), shareTestText(10, string(shareTestText(4, "spark")))...)
			body = append(body, shareTestText(1, string(entry))...)
		}
		return hex.EncodeToString(shareTestText(4, string(body))), nil
	})
	first := interactionEntry("20001")
	first.HasSpark = false
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{first, interactionEntry("20002")}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := s.syncTouchFriendSparks(ctx, 1, 10001); err != nil {
			t.Fatal(err)
		}
	}
	got, err := friendlibrary.Load(ctx, s.db, 1)
	if err != nil || len(got.Friends) != 2 || calls != 1 {
		t.Fatalf("library=%+v calls=%d err=%v", got, calls, err)
	}
	for _, f := range got.Friends {
		if !f.HasSpark {
			t.Fatalf("spark missing: %+v", f)
		}
	}
}
