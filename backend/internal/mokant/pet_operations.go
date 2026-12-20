package mokant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func (c *Client) readPetOperation(ctx context.Context, selfID int64, operation string, request map[string]any) (json.RawMessage, error) {
	return c.petAction(ctx, "qqpet_operation", selfID, request, operation, true)
}

func (c *Client) GetPetOperationCatalog(ctx context.Context, selfID int64) (json.RawMessage, error) {
	return c.readPetOperation(ctx, selfID, "catalog", map[string]any{})
}

func (c *Client) GetPetPKFriends(ctx context.Context, selfID int64, cursor string) (json.RawMessage, error) {
	request := map[string]any{}
	if cursor != "" {
		request["cursor"] = cursor
	}
	return c.readPetOperation(ctx, selfID, "pk.friends", request)
}

func (c *Client) GetFriendPetProfile(ctx context.Context, selfID int64, friendID, petID string) (json.RawMessage, error) {
	request := map[string]any{"friend_id": friendID}
	if petID != "" {
		request["pet_id"] = petID
	}
	raw, err := c.readPetOperation(ctx, selfID, "friend.profile", request)
	if err == nil || petID != "" || !strings.Contains(err.Error(), "pet_owner_mismatch:") {
		return raw, err
	}

	// The node's implicit lookup can return another owner's profile.
	// Use the same account's directory to resolve an explicit target.
	petID, lookupErr := c.findPKFriendPetID(ctx, selfID, friendID)
	if lookupErr != nil {
		return nil, fmt.Errorf("%w（查询好友宠物目录失败: %v）", err, lookupErr)
	}
	if petID == "" {
		return nil, err
	}
	request["pet_id"] = petID
	raw, err = c.readPetOperation(ctx, selfID, "friend.profile", request)
	if err != nil {
		return nil, err
	}
	var profile struct {
		PetID     string `json:"pet_id"`
		FriendUIN string `json:"friend_uin"`
		UserID    string `json:"user_id"`
	}
	if json.Unmarshal(PetOperationResponse(raw, "friend.profile"), &profile) != nil ||
		profile.PetID != petID || (profile.FriendUIN != "" && profile.FriendUIN != friendID) ||
		(profile.UserID != "" && profile.UserID != friendID) {
		return nil, fmt.Errorf("pet_owner_mismatch: 好友档案与目录记录不匹配")
	}
	return raw, nil
}

func (c *Client) findPKFriendPetID(ctx context.Context, selfID int64, friendID string) (string, error) {
	seen := map[string]bool{}
	for cursor := ""; !seen[cursor]; {
		seen[cursor] = true
		raw, err := c.GetPetPKFriends(ctx, selfID, cursor)
		if err != nil {
			return "", err
		}
		var page struct {
			Friends []struct {
				UserID string `json:"user_id"`
				PetID  string `json:"pet_id"`
			} `json:"friends"`
			NextCursor string `json:"next_cursor"`
			HasMore    bool   `json:"has_more"`
		}
		if err := json.Unmarshal(PetOperationResponse(raw, "pk.friends"), &page); err != nil {
			return "", err
		}
		for _, row := range page.Friends {
			if row.UserID == friendID && strings.TrimSpace(row.PetID) != "" {
				return row.PetID, nil
			}
		}
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return "", nil
}

func (c *Client) VisitFriendPet(ctx context.Context, selfID int64, friendID, petID string) (json.RawMessage, error) {
	return c.writePetOperation(ctx, selfID, "friend.visit", map[string]any{"friend_id": friendID, "pet_id": petID})
}

func (c *Client) writePetOperation(ctx context.Context, selfID int64, operation string, request map[string]any) (json.RawMessage, error) {
	raw, err := c.petAction(ctx, "qqpet_operation", selfID, request, operation, false)
	if err != nil {
		return nil, err
	}
	var receipt struct {
		Submitted bool   `json:"submitted"`
		StoryID   string `json:"story_id"`
	}
	if json.Unmarshal(PetOperationResponse(raw, operation), &receipt) != nil || !receipt.Submitted ||
		((operation == "activity.start" || operation == "pk.start") && receipt.StoryID == "") {
		return nil, fmt.Errorf("%s 的提交结果无法确认，请刷新状态后再操作", operation)
	}
	return raw, nil
}

// PetOperationResponse distinguishes the normalized operation response from a legacy frame.
func PetOperationResponse(raw []byte, operation string) json.RawMessage {
	var frame struct {
		Data struct {
			Operation string          `json:"operation"`
			Response  json.RawMessage `json:"response"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &frame) == nil && frame.Data.Operation == operation {
		return frame.Data.Response
	}
	return nil
}

type PetActivitySnapshot struct {
	StoryID   *string `json:"story_id"`
	StateCode *int64  `json:"state_code"`
	Remaining *int64  `json:"remaining_seconds"`
	Finished  *bool   `json:"finished"`
}

func ReadPetActivitySnapshot(raw []byte) (PetActivitySnapshot, bool) {
	var snapshot PetActivitySnapshot
	err := json.Unmarshal(PetOperationResponse(raw, "activity.status"), &snapshot)
	return snapshot, err == nil && snapshot.StoryID != nil && snapshot.StateCode != nil &&
		snapshot.Remaining != nil && *snapshot.Remaining >= 0
}

func (s PetActivitySnapshot) Idle() bool {
	if s.StoryID == nil || s.StateCode == nil || s.Remaining == nil || *s.StateCode != 0 || *s.Remaining != 0 {
		return false
	}
	// The node can retain the completed story ID after the pet returns to idle.
	return strings.TrimSpace(*s.StoryID) == "" || (s.Finished != nil && *s.Finished)
}

func PetMutationVerified(raw []byte, operation string) bool {
	current := PetOperationResponse(raw, operation)
	if current == nil {
		return true
	}
	var receipt struct {
		EffectVerified bool `json:"effect_verified"`
	}
	return json.Unmarshal(current, &receipt) == nil && receipt.EffectVerified
}

// BiscuitStock treats an absent or null count as unknown rather than empty.
func BiscuitStock(raw []byte) (int64, bool) {
	var catalog struct {
		BiscuitCount *int64 `json:"biscuit_count"`
		Foods        []struct {
			Name    string `json:"name"`
			Balance *int64 `json:"balance"`
		} `json:"foods"`
	}
	if json.Unmarshal(PetOperationResponse(raw, "food.catalog"), &catalog) != nil {
		return 0, false
	}
	if catalog.BiscuitCount != nil && *catalog.BiscuitCount >= 0 {
		return *catalog.BiscuitCount, true
	}
	for _, food := range catalog.Foods {
		if food.Name == "饼干" && food.Balance != nil && *food.Balance >= 0 {
			return *food.Balance, true
		}
	}
	return 0, false
}

// BathStock reads the complete normalized inventory, including a known zero for unowned items.
func BathStock(raw []byte, itemID string) (int64, bool) {
	var items []struct {
		ItemID string `json:"item_id"`
		Count  *int64 `json:"count"`
	}
	if json.Unmarshal(PetOperationResponse(raw, "bath.inventory"), &items) != nil || items == nil {
		return 0, false
	}
	for _, item := range items {
		if item.ItemID == itemID {
			if item.Count == nil || *item.Count < 0 {
				return 0, false
			}
			return *item.Count, true
		}
	}
	return 0, true
}
