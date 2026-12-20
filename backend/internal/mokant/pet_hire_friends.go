package mokant

import (
	"context"
	"fmt"
	"strconv"
)

// PetHireFriend comes from the game's employment ranking (source=6).
// Missing state/bonus fields are unknown, rather than zero or available.
type PetHireFriend struct {
	QQ, PetID              string
	State, Bonus           uint64
	StateKnown, BonusKnown bool
}

func decodePetHireFriends(body wireMessage) ([]PetHireFriend, string, bool, error) {
	if f, ok := body.field(2); ok && f.wire != 2 {
		return nil, "", false, errWelfarePacket
	}
	if f, ok := body.field(3); ok && (f.wire != 0 || f.value > 1) {
		return nil, "", false, errWelfarePacket
	}
	var out []PetHireFriend
	for _, row := range body[1] {
		if row.wire != 2 {
			return nil, "", false, errWelfarePacket
		}
		entry, err := readWireMessage(row.bytes)
		if err != nil {
			return nil, "", false, err
		}
		pet, err := dailyShareMessage(entry, 1)
		if err != nil {
			return nil, "", false, err
		}
		item := PetHireFriend{QQ: wireText(pet, 5), PetID: wireText(pet, 8)}
		qq, err := strconv.ParseInt(item.QQ, 10, 64)
		if err != nil || qq <= 0 || strconv.FormatInt(qq, 10) != item.QQ || item.PetID == "" {
			return nil, "", false, errWelfarePacket
		}
		if f, ok := entry.field(3); ok {
			if f.wire != 0 {
				return nil, "", false, errWelfarePacket
			}
			item.State, item.StateKnown = f.value, true
		}
		if _, ok := entry.field(13); ok {
			bonus, err := dailyShareMessage(entry, 13)
			if err != nil {
				return nil, "", false, err
			}
			if f, ok := bonus.field(1); ok {
				if f.wire != 0 {
					return nil, "", false, errWelfarePacket
				}
				item.Bonus, item.BonusKnown = f.value, true
			}
		}
		out = append(out, item)
	}
	return out, wireText(body, 2), wireNumber(body, 3) == 1, nil
}

// ListPetHireFriends reads all pages, never the general QQ friend directory.
// A partial or inconsistent ranking cannot establish the highest bonus.
func (c *Client) ListPetHireFriends(ctx context.Context, selfID int64) ([]PetHireFriend, error) {
	var out []PetHireFriend
	cursor := ""
	seenCursor := map[string]bool{}
	seen := map[string]PetHireFriend{}
	for page := 0; page < 2000; page++ {
		var request []byte
		if cursor != "" {
			request = appendPacketBytes(request, 1, cursor)
		}
		request = packetNumber(request, 2, 6)
		request = packetNumber(request, 6, 0)
		packet, err := c.welfarePacket(ctx, selfID, 0x985d, 0, request)
		body, err := packetBody(packet, err)
		if err != nil {
			return nil, err
		}
		items, next, more, err := decodePetHireFriends(body)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if old, ok := seen[item.QQ]; ok {
				if old != item {
					return nil, fmt.Errorf("employment ranking changed while paging")
				}
				continue
			}
			seen[item.QQ] = item
			out = append(out, item)
		}
		if !more {
			return out, nil
		}
		if next == "" || next == cursor || seenCursor[next] {
			return nil, fmt.Errorf("employment ranking cursor did not advance")
		}
		seenCursor[next], cursor = true, next
	}
	return nil, fmt.Errorf("employment ranking exceeded page limit")
}
