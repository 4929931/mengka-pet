package mokant

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

type ActivityItem struct {
	StoryID, Name    string
	Group, ID, Stock uint64
	Available, Used  bool
}

func (c *Client) GetActivityItem(ctx context.Context, selfID int64, petID, name string) (ActivityItem, error) {
	b := packetNumber(nil, 1, 6000)
	b = appendPacketBytes(b, 2, petID)
	b = packetNumber(b, 100, 2)
	p, e := c.welfarePacket(ctx, selfID, 0x975c, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return ActivityItem{}, e
	}
	story := wireText(body, 3)
	if strings.HasPrefix(story, "6100_") && (name == "高钙奶" || name == "咕噜酸奶") || strings.HasPrefix(story, "6400_") && (name == "波波奶茶" || name == "元气美式") {
		return c.getActivityItemProcess(ctx, selfID, petID, story, name)
	}
	return ActivityItem{}, nil
}

func (c *Client) getActivityItemProcess(ctx context.Context, selfID int64, petID, story, name string) (ActivityItem, error) {
	result := ActivityItem{StoryID: story, Name: name}
	b := appendPacketBytes(nil, 1, story)
	b = appendPacketBytes(b, 2, petID)
	b = packetNumber(b, 100, 2)
	p, e := c.welfarePacket(ctx, selfID, 0x975f, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return result, e
	}
	expected := uint64(6400)
	if strings.HasPrefix(story, "6100_") {
		expected = 6100
	}
	if wireNumber(body, 5) != expected || wireNumber(body, 3) != 7 {
		return result, nil
	}
	options, e := dailyShareMessage(body, 16)
	if e != nil {
		return result, e
	}
	for _, row := range options[2] {
		option, e := readWireMessage(row.bytes)
		if e != nil {
			return result, e
		}
		item, e := dailyShareMessage(option, 1)
		if e != nil {
			return result, e
		}
		if wireText(item, 7) != name {
			continue
		}
		result.Group = wireNumber(option, 7)
		result.ID = wireNumber(item, 1)
		if result.Group != 356 && result.Group != 357 {
			return result, errWelfarePacket
		}
		shop, e := dailyShareMessage(item, 8)
		if e != nil {
			return result, e
		}
		owned, e := dailyShareMessage(shop, 2)
		if e != nil {
			return result, e
		}
		result.Stock = wireNumber(owned, 5)
		result.Used = wireNumber(option, 5) > 0 || wireNumber(option, 3) == 2 || wireNumber(option, 3) == 3
		result.Available = !result.Used && result.ID > 0 && result.Stock > 0 && wireNumber(option, 2) == 1 && wireNumber(option, 4) > 0 && wireNumber(owned, 3) == 1
		return result, nil
	}
	return result, nil
}

// Use one owned serving, with a fresh eligibility read and independent stock check.
func (c *Client) UseActivityItem(ctx context.Context, selfID int64, petID string, state ActivityItem) error {
	if !state.Available || state.Stock == 0 {
		return ErrActionNotSent
	}
	fresh, e := c.GetActivityItem(ctx, selfID, petID, state.Name)
	if e != nil {
		return e
	}
	if !fresh.Available || fresh.StoryID != state.StoryID || fresh.ID != state.ID || fresh.Group != state.Group || fresh.Stock != state.Stock {
		return ErrActionNotSent
	}
	nonce := make([]byte, 16)
	if _, e = rand.Read(nonce); e != nil {
		return e
	}
	b := appendPacketBytes(nil, 1, petID)
	b = appendPacketBytes(b, 2, state.StoryID)
	b = packetNumber(b, 3, state.Group)
	item := packetNumber(nil, 1, state.Group)
	item = packetNumber(item, 2, state.ID)
	item = packetNumber(item, 3, 1)
	b = appendPacketBytes(b, 4, string(item))
	b = appendPacketBytes(b, 5, hex.EncodeToString(nonce))
	p, e := c.welfarePacket(ctx, selfID, 0x9d9e, 0, b)
	body, e := packetBody(p, e)
	if e != nil {
		return e
	}
	receipt, e := dailyShareMessage(body, 1)
	if e != nil {
		return e
	}
	if wireNumber(receipt, 1) != state.Group || wireNumber(receipt, 2) != state.ID || wireNumber(receipt, 3)+1 != state.Stock {
		return fmt.Errorf("道具消耗回执未确认")
	}
	after, e := c.getActivityItemProcess(ctx, selfID, petID, state.StoryID, state.Name)
	if e != nil {
		return e
	}
	if after.Stock+1 != state.Stock {
		return fmt.Errorf("道具库存复查未确认")
	}
	return nil
}

// SubmitMemberReward sends the same one-click request as the game. The offer
// list in the non-member capture is not proof of eligibility or a grant.
func (c *Client) SubmitMemberReward(ctx context.Context, selfID int64) (bool, error) {
	p, e := c.welfarePacket(ctx, selfID, 0x9bd4, 0, nil)
	body, e := packetBody(p, e)
	if e != nil {
		return false, e
	}
	// Keep the response separate from a verified inventory change.
	return len(body[2]) > 0 && wireText(body, 3) != "", nil
}
