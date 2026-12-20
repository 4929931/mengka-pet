package mokant

import (
	"context"
	"fmt"
	"strconv"
)

// PetRankFriend is a pet-owning entry returned by the level friend list.
// BagID is a candidate hint, not proof that a claim can succeed.
type PetRankFriend struct {
	QQ, PetID, BagID string
	Level            uint64
	HasSpark         bool
}

func decodePetFriendRank(body wireMessage) ([]PetRankFriend, string, bool, error) {
	if f, ok := body.field(2); ok && f.wire != 2 {
		return nil, "", false, errWelfarePacket
	}
	if f, ok := body.field(3); ok && f.wire != 0 {
		return nil, "", false, errWelfarePacket
	}
	var out []PetRankFriend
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
		item := PetRankFriend{QQ: wireText(pet, 5), PetID: wireText(pet, 8)}
		if qq, err := strconv.ParseInt(item.QQ, 10, 64); err != nil || qq <= 0 || strconv.FormatInt(qq, 10) != item.QQ || item.PetID == "" {
			return nil, "", false, errWelfarePacket
		}
		if _, ok := entry.field(10); ok {
			spark, err := dailyShareMessage(entry, 10)
			if err != nil {
				return nil, "", false, err
			}
			item.HasSpark = wireText(spark, 4) != ""
		}
		if _, ok := pet.field(13); ok {
			level, err := dailyShareMessage(pet, 13)
			if err != nil {
				return nil, "", false, err
			}
			item.Level = wireNumber(level, 1)
		}
		if _, ok := entry.field(21); ok {
			bag, err := dailyShareMessage(entry, 21)
			if err != nil {
				return nil, "", false, err
			}
			item.BagID = wireText(bag, 1)
		}
		out = append(out, item)
	}
	more := wireNumber(body, 3)
	if more > 1 {
		return nil, "", false, errWelfarePacket
	}
	return out, wireText(body, 2), more == 1, nil
}

// ListPetLevelFriends uses the captured source=2 level list, not the broad
// source=3 relation recommendations or the class list (0x9c71).
// A failed/repeating cursor never returns a partial list as a complete result.
func (c *Client) ListPetLevelFriends(ctx context.Context, selfID int64) ([]PetRankFriend, error) {
	var out []PetRankFriend
	cursor := ""
	seenCursor := map[string]bool{}
	seenQQ := map[string]PetRankFriend{}
	for page := 0; page < 2000; page++ {
		var request []byte
		if cursor != "" {
			request = appendPacketBytes(request, 1, cursor)
		}
		request = packetNumber(request, 2, 2)
		request = packetNumber(request, 6, 0)
		p, err := c.welfarePacket(ctx, selfID, 0x985d, 0, request)
		body, err := packetBody(p, err)
		if err != nil {
			return nil, err
		}
		items, next, more, err := decodePetFriendRank(body)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if old, found := seenQQ[item.QQ]; found {
				if old != item {
					return nil, fmt.Errorf("pet friend list changed while paging")
				}
				continue
			}
			seenQQ[item.QQ] = item
			out = append(out, item)
		}
		if !more {
			return out, nil
		}
		if next == "" || next == cursor || seenCursor[next] {
			return nil, fmt.Errorf("pet friend list cursor did not advance")
		}
		seenCursor[next] = true
		cursor = next
	}
	return nil, fmt.Errorf("pet friend list exceeded page limit")
}
