package mokant

import (
	"context"
	"fmt"
	"time"
)

// GetNativePetCoins reads a fresh numeric-metrics packet, bypassing read caches.
func (c *Client) GetNativePetCoins(ctx context.Context, selfID int64, petID string) (int64, error) {
	if petID == "" {
		return 0, ErrActionNotSent
	}

	request := appendPacketBytes(nil, 1, petID)
	request = appendPacketBytes(request, 2, string([]byte{5}))
	p, err := c.welfarePacket(ctx, selfID, 0x9acb, 0, request)
	body, err := packetBody(p, err)
	if err != nil {
		return 0, err
	}
	found := false
	var coins uint64
	for _, row := range body[1] {
		if row.wire != 2 {
			return 0, errWelfarePacket
		}
		entry, e := readWireMessage(row.bytes)
		if e != nil {
			return 0, e
		}
		if wireNumber(entry, 1) != 5 {
			continue
		}
		if found {
			return 0, errWelfarePacket
		}
		found = true
		gold, e := dailyShareMessage(entry, 2)
		if e != nil {
			return 0, e
		}
		f, ok := gold.field(1)
		if ok && f.wire != 0 {
			return 0, errWelfarePacket
		}
		coins = f.value
	}
	if !found || coins > 1<<63-1 {
		return 0, errWelfarePacket
	}
	return int64(coins), nil
}

// TouchFriendPetCoins serializes this client's state flows, submits once and
// polls only the balance. A delta is an observed net change, not an itemized
// reward receipt: other sessions or incoming rewards can also affect it.
func (c *Client) TouchFriendPetCoins(ctx context.Context, selfID int64, friendUIN, friendPetID, ownPetID string) (result TouchFriendResult, err error) {
	err = c.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
		before, e := c.GetNativePetCoins(flow, selfID, ownPetID)
		if e != nil {
			return fmt.Errorf("摸一摸前金币读取失败，未发送动作: %v: %w", e, ErrActionNotSent)
		}
		result.CoinsBefore = before
		if _, e = c.TouchFriendPet(flow, selfID, friendUIN, friendPetID); e != nil {
			return e
		}
		for attempt := 0; attempt < 4; attempt++ {
			if attempt > 0 {
				timer := time.NewTimer(time.Second)
				select {
				case <-flow.Done():
					timer.Stop()
					result.BalanceError = flow.Err().Error()
					return nil
				case <-timer.C:
				}
			}
			after, readErr := c.GetNativePetCoins(flow, selfID, ownPetID)
			if readErr != nil {
				result.BalanceError = readErr.Error()
				continue
			}
			result.BalanceError = ""
			result.CoinsAfter, result.CoinsDelta, result.BalanceChecked = after, after-before, true
			if after != before {
				break
			}
		}
		return nil
	})
	return
}

func (r TouchFriendResult) BalanceMessage() string {
	if !r.BalanceChecked {
		return "摸一摸请求成功，金币核对未完成：" + r.BalanceError
	}
	if r.CoinsDelta > 0 {
		return fmt.Sprintf("摸一摸请求成功，金币 %d → %d，净增加 %d", r.CoinsBefore, r.CoinsAfter, r.CoinsDelta)
	}
	if r.CoinsDelta < 0 {
		return fmt.Sprintf("摸一摸请求成功，金币 %d → %d，净变化 %d，奖励无法确认", r.CoinsBefore, r.CoinsAfter, r.CoinsDelta)
	}
	return fmt.Sprintf("摸一摸请求成功，金币 %d → %d，未观察到金币增加", r.CoinsBefore, r.CoinsAfter)
}
