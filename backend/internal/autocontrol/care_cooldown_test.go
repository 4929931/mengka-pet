package autocontrol

import (
	"testing"
	"time"

	"qq-pet/backend/internal/timeutil"
)

func TestCareCooldownPersistsAndControlsSharedSlot(t *testing.T) {
	s := newCompletionFixture(t)
	config, err := LoadConfig(t.Context(), s.db, 1)
	if err != nil || config.CareCooldownSeconds != 60 {
		t.Fatalf("default cooldown: %d, %v", config.CareCooldownSeconds, err)
	}
	config.CareCooldownSeconds = 10
	if err := SaveConfigSettings(t.Context(), s.db, 1, config); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(t.Context(), s.db, 1)
	if err != nil || loaded.CareCooldownSeconds != 10 {
		t.Fatalf("saved cooldown: %d, %v", loaded.CareCooldownSeconds, err)
	}
	s.lastCareAt[1] = timeutil.Current().Add(-20 * time.Second)
	if !s.tryAcquireCareSlotWithCooldown(1, careCooldown(loaded)) || s.tryAcquireCareSlotWithCooldown(1, careCooldown(loaded)) {
		t.Fatal("configured cooldown must permit due care and block another concurrent pass")
	}
	if !s.tryAcquireCareSlotWithCooldown(2, careCooldown(loaded)) {
		t.Fatal("another account must have an independent cooldown")
	}
	loaded.CareCooldownSeconds = 0 // Older clients omit the setting.
	if err := SaveConfigSettings(t.Context(), s.db, 1, loaded); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(t.Context(), s.db, 1)
	if err != nil || loaded.CareCooldownSeconds != 10 {
		t.Fatalf("omitted cooldown reset preferences: %+v, %v", loaded, err)
	}
	for _, invalid := range []int64{-1, 4, 3601} {
		loaded.CareCooldownSeconds = invalid
		if err := SaveConfigSettings(t.Context(), s.db, 1, loaded); err == nil {
			t.Fatalf("invalid cooldown accepted: %d", invalid)
		}
	}
}
