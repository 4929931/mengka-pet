package autocontrol

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
)

func TestSwitchSavesAreIndependentAndCannotResetPlanOrPause(t *testing.T) {
	ctx := context.Background()
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES (1,'10001'),(2,'10002');
		INSERT INTO pet_auto_control_configs(qq_binding_id, enabled, school_executed, start_restricted_failures)
		VALUES (1,1,8,3),(2,1,4,0)`); err != nil {
		t.Fatal(err)
	}
	for name, field := range switchFields {
		t.Run(name, func(t *testing.T) {
			before, err := LoadConfig(ctx, db, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, desired := range []bool{true, false} {
				if err := SaveSwitch(ctx, db, 1, name, desired); err != nil {
					t.Fatal(err)
				}
				got, err := LoadConfig(ctx, db, 1)
				if err != nil || *field(&got) != desired || got.SchoolExecuted != 8 || got.startGuard.failures != 3 {
					t.Fatalf("wrong bit or progress changed: %v", err)
				}
				for other, get := range switchFields {
					if other != name && *get(&got) != *get(&before) {
						t.Fatalf("%s changed unrelated switch %s", name, other)
					}
				}
			}
		})
	}
	if err := SaveSwitch(ctx, db, 1, "school_executed", true); !errors.Is(err, ErrUnknownSwitch) {
		t.Fatalf("non-switch accepted: %v", err)
	}
	stale, err := LoadConfig(ctx, db, 1)
	if err != nil {
		t.Fatal(err)
	}
	stale.Enabled, stale.AutoCoinBagSelfEnabled = true, true
	if err := SaveConfigSettings(ctx, db, 1, stale); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(ctx, db, 1)
	if err != nil || cfg.Enabled || cfg.AutoCoinBagSelfEnabled || cfg.startGuard.failures != 3 {
		t.Fatalf("stale form overwrote a saved switch or pause: cfg=%+v err=%v", cfg, err)
	}
	other, err := LoadConfig(ctx, db, 2)
	if err != nil || !other.Enabled || other.SchoolExecuted != 4 {
		t.Fatal("other account changed")
	}
}

func TestGuardedFeaturesObserveLatestBitsInsteadOfTickSnapshot(t *testing.T) {
	for _, tt := range []struct {
		name  string
		check feature
	}{
		{"enabled", mainActivity}, {"auto_hire_enabled", workHire}, {"auto_feed_enabled", petFeed},
		{"auto_bathe_enabled", petBathe}, {"auto_poke_enabled", friendPoke}, {"auto_feed_friend_enabled", friendFeed},
		{"auto_bathe_friend_enabled", friendBathe}, {"auto_coin_bag_self_enabled", selfCoinBag},
		{"auto_coin_bag_friend_enabled", friendCoinBag}, {"auto_touch_friend_enabled", friendTouch},
		{"auto_daily_share_enabled", dailyShare},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := newPokeWaitTestDB(t)
			if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES (1,'10001')`); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			s := &Scheduler{db: db}
			if tt.check == workHire {
				if err := SaveSwitch(ctx, db, 1, "enabled", true); err != nil {
					t.Fatal(err)
				}
			}
			for _, desired := range []bool{true, false} {
				if err := SaveSwitch(ctx, db, 1, tt.name, desired); err != nil {
					t.Fatal(err)
				}
				if got := s.featureEnabled(ctx, 1, tt.check); got != desired {
					t.Fatalf("eligibility %v want %v", got, desired)
				}
			}
			if s.featureEnabled(ctx, 2, tt.check) {
				t.Fatal("missing config must fail closed")
			}
		})
	}
}

func TestQueuedFriendCoinBagStopsIfSwitchClosesDuringMetricsQuery(t *testing.T) {
	var calls, claims atomic.Int64
	var s *Scheduler
	s = newFriendCareFixture(t, 1, func(action string, request map[string]any) (any, error) {
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9acb_0" {
			calls.Add(1)
			if err := SaveSwitch(context.Background(), s.db, 1, "auto_coin_bag_friend_enabled", false); err != nil {
				return nil, err
			}
			return bagTestMetrics("pet-2000001", "bag"), nil
		}
		if action == "send_packet" && request["cmd"] == "OidbSvcTrpcTcp.0x9d71_0" {
			claims.Add(1)
		}
		return nil, nil
	})
	ctx := context.Background()
	if err := SaveSwitch(ctx, s.db, 1, "auto_coin_bag_friend_enabled", true); err != nil {
		t.Fatal(err)
	}
	if err := publishInteractionLibrary(s.db, 1, []friendlibrary.Entry{interactionEntry("2000001")}); err != nil {
		t.Fatal(err)
	}
	item := coinBagClaimItem{qq: "10001", myPetID: "mine", friendQQ: "2000001", friendPetID: "pet-2000001", coinbagID: "bag"}
	s.claimOneFriendCoinBag(ctx, 1, item)
	s.claimOneFriendCoinBag(ctx, 1, item)
	if calls.Load() != 1 || claims.Load() != 0 {
		t.Fatalf("metrics calls=%d mutation frames=%d", calls.Load(), claims.Load())
	}
	_, err := s.client.RawAction(s.guard(ctx, 1, friendCoinBag), "local_mutation_probe", map[string]any{})
	if !errors.Is(err, mokant.ErrActionNotSent) {
		t.Fatalf("guard no longer reaches real transport: %v", err)
	}
}
