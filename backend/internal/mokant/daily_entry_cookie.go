package mokant

import (
	"context"
	"encoding/binary"
	"math"
)

const dailyEntryCookieService = 0x9c6d

type DailyEntryCookieReceipt struct {
	Stock   int
	Already bool
}

func (c *Client) ClaimDailyEntryCookie(ctx context.Context, selfID int64, petID string) (DailyEntryCookieReceipt, error) {
	// The request body carries the pet ID (field 1) and the daily entry source (field 100).
	body := appendPacketBytes(nil, 1, petID)
	body = binary.AppendUvarint(body, 100<<3)
	body = append(body, 2)
	packet, err := c.welfarePacket(ctx, selfID, dailyEntryCookieService, 0, body)
	if err != nil {
		return DailyEntryCookieReceipt{}, err
	}
	reply, _ := packet.field(4)
	if len(reply.bytes) == 0 {
		if len(packet[1]) > 0 || len(packet[3]) > 0 {
			return DailyEntryCookieReceipt{Already: true}, nil
		}
		return DailyEntryCookieReceipt{}, errWelfarePacket
	}
	fields, err := readWireMessage(reply.bytes)
	if err != nil {
		return DailyEntryCookieReceipt{}, err
	}
	stock, present := fields.field(1)
	if !present || stock.wire != 0 || stock.value > math.MaxInt32 {
		return DailyEntryCookieReceipt{}, errWelfarePacket
	}
	return DailyEntryCookieReceipt{Stock: int(stock.value)}, nil
}
