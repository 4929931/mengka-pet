package mokant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type WorkAdState struct {
	StoryID            string
	RecordMS           uint64
	TotalCoins, Bonus  uint64
	Claimed, Available bool
}

// GetWorkAd reads the settled story and its video reward state.
func (c *Client) GetWorkAd(ctx context.Context, selfID int64, petID, storyID string, recordMS uint64) (WorkAdState, error) {
	state := WorkAdState{StoryID: storyID, RecordMS: recordMS}
	if petID == "" || !strings.HasPrefix(storyID, "6400_") {
		return state, ErrActionNotSent
	}
	b := appendPacketBytes(nil, 1, petID)
	b = appendPacketBytes(b, 2, storyID)
	b = packetNumber(b, 3, recordMS)
	b = packetNumber(b, 4, 2)
	b = packetNumber(b, 100, 2)
	p, e := c.welfarePacket(ctx, selfID, 0x9874, 1, b)
	body, e := packetBody(p, e)
	if e != nil {
		return state, fmt.Errorf("work ad response: %w", e)
	}
	detail, e := dailyShareMessage(body, 1)
	if e != nil {
		return state, fmt.Errorf("work ad story detail: %w", e)
	}
	if wireText(detail, 6) != storyID || wireNumber(detail, 11) != 6400 {
		return state, fmt.Errorf("打工结算记录不匹配")
	}
	work, e := dailyShareMessage(detail, 16)
	if e != nil {
		return state, fmt.Errorf("work ad settlement: %w", e)
	}
	owner, e := dailyShareMessage(work, 3)
	if e != nil || wireText(owner, 4) != petID {
		return state, fmt.Errorf("打工结算宠物不匹配")
	}
	total, ok := work.field(7)
	// Protobuf omits a zero total. A completed story can legitimately have no
	// coins and no video offer; keep validating its owner and story above.
	if ok && total.wire != 0 {
		return state, fmt.Errorf("work ad total coins missing or invalid: %w", errWelfarePacket)
	}
	state.TotalCoins = total.value
	offers := 0
	for _, row := range work[18] {
		entry, e := readWireMessage(row.bytes)
		if e != nil {
			return state, e
		}
		if !strings.Contains(wireText(entry, 4), "看视频") {
			continue
		}
		flags, e := dailyShareMessage(entry, 5)
		if e != nil {
			return state, e
		}
		amount, ok := flags.field(2)
		if !ok || amount.wire != 0 || amount.value == 0 {
			return state, errWelfarePacket
		}
		offers++
		state.Bonus = amount.value
		state.Claimed = wireNumber(flags, 1) == 1
		state.Available = !state.Claimed
	}
	if offers > 1 {
		return state, errWelfarePacket
	}
	return state, nil
}

func workAdBundle(petID, storyID string) []byte {
	item, _ := json.Marshal(map[string]string{"petId": petID, "storyId": storyID})
	return appendPacketBytes(adNumber(nil, 1, 60), 2, string(item))
}

// ClaimWorkAd uses the same credential/report protocol as milk, with story reward type 60.
// Callers must reserve the account/story persistently before invoking this method;
// an ambiguous result must not cause another advertisement report.
func (c *Client) ClaimWorkAd(ctx context.Context, selfID int64, petID string, before WorkAdState) (WorkAdState, error) {
	if petID == "" || !strings.HasPrefix(before.StoryID, "6400_") || !before.Available || before.Claimed || before.Bonus == 0 {
		return before, ErrActionNotSent
	}
	check := func(ctx context.Context) error {
		fresh, err := c.GetWorkAd(ctx, selfID, petID, before.StoryID, before.RecordMS)
		if err != nil {
			return err
		}
		if !fresh.Available || fresh.Claimed || fresh.Bonus != before.Bonus || fresh.TotalCoins != before.TotalCoins {
			return fmt.Errorf("打工视频奖励资格或结算金币已变化")
		}
		return nil
	}
	if err := check(ctx); err != nil {
		return before, err
	}
	if err := c.claimRewardAd(ctx, selfID, workAdBundle(petID, before.StoryID), check); err != nil {
		return before, err
	}
	after, err := c.GetWorkAd(ctx, selfID, petID, before.StoryID, before.RecordMS)
	if err != nil {
		return before, err
	}
	if !after.Claimed || after.Bonus != before.Bonus || after.TotalCoins < before.TotalCoins || after.TotalCoins-before.TotalCoins != before.Bonus {
		return after, fmt.Errorf("打工视频奖励金币增量未确认")
	}
	return after, nil
}
