package mokant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Captured successful work hire: 0x975e_1, target is nested field 4.
// The response must identify both the new story and the hired pet.
func (c *Client) startHiredWork(ctx context.Context, selfID int64, petID, option string, subType int64, hire HireTarget) (raw json.RawMessage, err error) {
	if selfID <= 0 || petID == "" || option == "" || subType <= 0 || !hire.Valid() {
		return nil, ErrActionNotSent
	}
	err = c.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
		if lease, ok := flow.Value(petFlowKey{}).(*petFlowMarker); ok {
			lease.owner.invalidatePetReads(selfID)
			defer lease.owner.invalidatePetReads(selfID)
		}
		body := packetNumber(nil, 1, 6400)
		body = appendPacketBytes(body, 2, petID)
		target := appendPacketBytes(nil, 1, hire.PetID)
		target = appendPacketBytes(target, 2, hire.UIN)
		body = appendPacketBytes(body, 4, string(target))
		body = appendPacketBytes(body, 6, option)
		body = packetNumber(body, 7, uint64(subType))
		body = packetNumber(body, 100, 2)
		packet, e := c.welfarePacket(flow, selfID, 0x975e, 1, body)
		response, e := packetBody(packet, e)
		if e != nil {
			return e
		}
		story := wireText(response, 1)
		status, e := dailyShareMessage(response, 4)
		if e != nil {
			return fmt.Errorf("雇佣开工回执未确认，请查询活动状态")
		}
		friend, e := dailyShareMessage(status, 6)
		if e != nil || !strings.HasPrefix(story, "6400_") || len(story) <= 5 || wireNumber(status, 1) != 51 || wireNumber(status, 3) == 0 || wireText(friend, 1) != hire.PetID || wireText(friend, 2) != hire.UIN {
			return fmt.Errorf("雇佣开工回执未确认，请查询活动状态")
		}
		raw, e = json.Marshal(map[string]any{"data": map[string]any{"operation": "activity.start", "response": map[string]any{
			"submitted": true, "story_id": story, "duration_seconds": wireNumber(status, 3), "friend_id": hire.UIN, "friend_pet_id": hire.PetID,
		}}})
		return e
	})
	return
}
