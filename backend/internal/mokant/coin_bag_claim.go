package mokant

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Both own and friend bags use the claimant's pet ID. No owner ID is replayed.
func (c *Client) snatchCoinBagPacket(ctx context.Context, selfID int64, petID, bagID string) (json.RawMessage, error) {
	if strings.TrimSpace(petID) == "" || strings.TrimSpace(bagID) == "" {
		return nil, ErrActionNotSent
	}
	request := appendPacketBytes(nil, 1, petID)
	request = appendPacketBytes(request, 3, bagID)
	packet, err := c.welfarePacket(ctx, selfID, 0x9d71, 0, request)
	body, err := packetBody(packet, err)
	if err != nil {
		return nil, err
	}
	detail, err := dailyShareMessage(body, 1)
	if err != nil {
		return nil, err
	}
	bag, err := dailyShareMessage(detail, 1)
	if err != nil {
		return nil, err
	}
	if wireText(bag, 1) != bagID {
		return nil, fmt.Errorf("福袋领取回执 ID 不匹配")
	}
	for _, field := range detail[2] {
		info, e := readWireMessage(field.bytes)
		if e != nil {
			return nil, e
		}
		if wireText(info, 2) != petID {
			continue
		}
		coins := wireNumber(info, 4)
		if coins == 0 {
			return nil, fmt.Errorf("福袋领取金币未确认")
		}
		// Preserve the scheduler/API's local JSON contract, never the remote action.
		return json.Marshal(map[string]any{"data": map[string]any{"response": map[string]any{"snatch_info": map[string]any{
			"pet_id": petID, "coins": strconv.FormatUint(coins, 10), "coinbag_id": bagID,
		}}}})
	}
	return nil, fmt.Errorf("福袋回执未找到当前宠物的领取记录")
}
