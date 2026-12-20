package mokant

import (
	"context"
	"fmt"
)

// Read both item categories directly; stock remains readable outside an activity.
func (c *Client) GetBoostInventory(ctx context.Context, selfID int64, petID string) (map[string]uint64, map[string]string) {
	stocks, failures := map[string]uint64{}, map[string]string{}
	for group, names := range map[uint64][]string{356: {"高钙奶", "咕噜酸奶"}, 357: {"波波奶茶", "元气美式"}} {
		request := packetNumber(appendPacketBytes(nil, 1, petID), 2, group)
		packet, err := c.welfarePacket(ctx, selfID, 0x9bd6, 1, request)
		body, err := packetBody(packet, err)
		var values map[string]uint64
		if err == nil {
			values, err = parseBoostStocks(body)
		}
		for _, name := range names {
			if err != nil {
				failures[name] = err.Error()
			} else if stock, ok := values[name]; ok {
				stocks[name] = stock
			} else {
				failures[name] = "库存响应未包含该道具"
			}
		}
	}
	return stocks, failures
}

func parseBoostStocks(body wireMessage) (map[string]uint64, error) {
	stocks := map[string]uint64{}
	for _, row := range body[2] {
		if row.wire != 2 {
			return nil, errWelfarePacket
		}
		item, err := readWireMessage(row.bytes)
		if err != nil {
			return nil, err
		}
		name := wireText(item, 7)
		if name == "" {
			continue
		}
		shop, err := dailyShareMessage(item, 8)
		if err != nil {
			return nil, err
		}
		owned, err := dailyShareMessage(shop, 2)
		if err != nil {
			return nil, err
		}
		count, present := owned.field(5)
		if present && count.wire != 0 {
			return nil, fmt.Errorf("道具库存数量格式无效")
		}
		stocks[name] = count.value
	}
	return stocks, nil
}
