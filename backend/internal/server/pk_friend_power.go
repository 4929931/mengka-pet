package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"qq-pet/backend/internal/mokant"
)

// pk.friends may contain placeholder zeroes. Query power only for this page,
// preserving pagination and individual failures instead of losing the list.
func completePKFriendPower(ctx context.Context, raw json.RawMessage, fetch func(context.Context, string) (json.RawMessage, error)) (json.RawMessage, error) {
	var page map[string]json.RawMessage
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	var friends []map[string]any
	if err := json.Unmarshal(page["friends"], &friends); err != nil {
		return nil, err
	}
	jobs := make(chan map[string]any, len(friends))
	for _, friend := range friends {
		jobs <- friend
	}
	close(jobs)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for friend := range jobs {
				friend["power_known"] = false
				petID, _ := friend["pet_id"].(string)
				readCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				var power struct {
					PetID string   `json:"pet_id"`
					Power *float64 `json:"power"`
					Type  int      `json:"dominant_type"`
				}
				var err error
				if petID == "" {
					err = fmt.Errorf("缺少宠物 ID")
				} else {
					var data json.RawMessage
					data, err = fetch(readCtx, petID)
					if err == nil {
						err = json.Unmarshal(mokant.PetOperationResponse(data, "pk.power"), &power)
					}
					if err == nil && (power.PetID != petID || power.Power == nil || *power.Power < 0 || power.Type <= 0) {
						err = fmt.Errorf("战力响应缺少有效类型、战力或宠物 ID 不匹配")
					}
				}
				cancel()
				if err != nil {
					friend["power_error"] = err.Error()
					friend["dominant_type"] = 0
					continue
				}
				friend["power_known"] = true
				friend["power"] = *power.Power
				friend["displayed_pk_power"] = *power.Power
				friend["dominant_type"] = power.Type
			}
		}()
	}
	wg.Wait()
	page["friends"], _ = json.Marshal(friends)
	return json.Marshal(page)
}
