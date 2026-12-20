package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestCompletePKFriendPowerKeepsPartialFailuresAndPagination(t *testing.T) {
	raw := json.RawMessage(`{"friends":[{"pet_id":"good","dominant_type":0,"displayed_pk_power":0},{"pet_id":"failed"},{"pet_id":"wrong"}],"has_more":true,"next_cursor":"next"}`)
	got, err := completePKFriendPower(context.Background(), raw, func(_ context.Context, id string) (json.RawMessage, error) {
		if id == "failed" {
			return nil, errors.New("至少需要 64 级")
		}
		pet := id
		if id == "wrong" {
			pet = "another-pet"
		}
		return json.Marshal(map[string]any{"data": map[string]any{"operation": "pk.power", "response": map[string]any{"pet_id": pet, "power": 18097, "dominant_type": 3}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Friends []struct {
			Power     float64 `json:"power"`
			Displayed float64 `json:"displayed_pk_power"`
			Type      int     `json:"dominant_type"`
			Known     bool    `json:"power_known"`
			Error     string  `json:"power_error"`
		} `json:"friends"`
		HasMore    bool   `json:"has_more"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(got, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Friends) != 3 || !page.HasMore || page.NextCursor != "next" {
		t.Fatalf("pagination lost: %s", got)
	}
	good := page.Friends[0]
	if !good.Known || good.Power != 18097 || good.Displayed != 18097 || good.Type != 3 {
		t.Fatalf("placeholder not replaced: %s", got)
	}
	if page.Friends[1].Known || page.Friends[1].Error != "至少需要 64 级" || page.Friends[2].Known || page.Friends[2].Error == "" {
		t.Fatalf("failure or mismatched identity hidden: %s", got)
	}
}
