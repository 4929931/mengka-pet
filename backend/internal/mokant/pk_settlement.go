package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var errPKSettlementPending = errors.New("PK结算结果尚未生成")

type PKReward struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount"`
}

type PKSettlement struct {
	StoryID        string     `json:"story_id"`
	Result         string     `json:"result"`
	RewardMessage  string     `json:"reward_message"`
	Rewards        []PKReward `json:"rewards"`
	EffectVerified bool       `json:"effect_verified"`
	Submitted      bool       `json:"submitted"`
	AlreadySettled bool       `json:"already_settled"`
}

func (s PKSettlement) Summary() string {
	parts := []string{s.Result}
	for _, reward := range s.Rewards {
		parts = append(parts, fmt.Sprintf("%s%+d", reward.Name, reward.Amount))
	}
	if s.RewardMessage != "" {
		parts = append(parts, s.RewardMessage)
	}
	return strings.Join(parts, "；")
}

func pkSettleBody(petID, storyID string) []byte {
	b := appendPacketBytes(nil, 1, storyID)
	b = packetNumber(b, 2, 1000)
	b = appendPacketBytes(b, 3, petID)
	return packetNumber(b, 100, 2)
}

func parsePKSettlement(body wireMessage, petID, storyID string) (PKSettlement, error) {
	state := PKSettlement{StoryID: storyID, Rewards: []PKReward{}}
	if f, present := body.field(1); !present || (f.wire == 2 && len(f.bytes) == 0) {
		return state, errPKSettlementPending
	}
	detail, err := dailyShareMessage(body, 1)
	if err != nil {
		return state, err
	}
	if wireText(detail, 6) != storyID || wireNumber(detail, 11) != 6900 {
		return state, fmt.Errorf("PK结算记录与请求不匹配")
	}
	pk, err := dailyShareMessage(detail, 18)
	if err != nil {
		return state, err
	}
	owner, err := dailyShareMessage(pk, 3)
	if err != nil || wireText(owner, 4) != petID {
		return state, fmt.Errorf("PK结算宠物不匹配")
	}
	state.Result = strings.TrimSpace(wireText(pk, 8))
	if state.Result == "" {
		return state, errPKSettlementPending
	}
	state.RewardMessage = wireText(detail, 12)
	if rewards, present := detail.field(3); present && len(rewards.bytes) > 0 {
		list, err := dailyShareMessage(detail, 3)
		if err != nil {
			return state, err
		}
		for _, row := range list[1] {
			if row.wire != 2 {
				return state, errWelfarePacket
			}
			item, err := readWireMessage(row.bytes)
			if err != nil {
				return state, err
			}
			name := wireText(item, 2)
			amount, ok := item.field(3)
			if name == "" || !ok || amount.wire != 0 {
				return state, errWelfarePacket
			}
			state.Rewards = append(state.Rewards, PKReward{Name: name, Amount: int64(amount.value)})
		}
	}
	state.EffectVerified = true
	return state, nil
}

func (c *Client) getNativePKSettlement(ctx context.Context, selfID int64, petID, storyID string) (PKSettlement, error) {
	b := appendPacketBytes(nil, 1, petID)
	b = appendPacketBytes(b, 2, storyID)
	b = packetNumber(b, 3, 0)
	b = packetNumber(b, 4, 2)
	b = packetNumber(b, 100, 2)
	p, err := c.welfarePacket(ctx, selfID, 0x9874, 1, b)
	body, err := packetBody(p, err)
	if err != nil {
		return PKSettlement{}, err
	}
	return parsePKSettlement(body, petID, storyID)
}

// The shared manual/automatic entry point builds both packets in this project.
// Read an existing receipt first; never resubmit settlement after a read timeout.
func (c *Client) settleNativePK(ctx context.Context, selfID int64, petID, storyID string) (raw json.RawMessage, err error) {
	if selfID <= 0 || petID == "" || !strings.HasPrefix(storyID, "6900_") || len(storyID) == len("6900_") {
		return nil, ErrActionNotSent
	}
	err = c.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
		state, readErr := c.getNativePKSettlement(flow, selfID, petID, storyID)
		if readErr == nil {
			state.AlreadySettled = true
		} else {
			if !errors.Is(readErr, errPKSettlementPending) {
				return readErr
			}
			if flow.Err() != nil {
				return flow.Err()
			}
			if _, e := c.welfarePacket(flow, selfID, 0x9760, 1, pkSettleBody(petID, storyID)); e != nil {
				return e
			}
			for attempt := 0; attempt < 3; attempt++ {
				if attempt > 0 {
					timer := time.NewTimer(time.Second)
					select {
					case <-flow.Done():
						timer.Stop()
						return flow.Err()
					case <-timer.C:
					}
				}
				state, readErr = c.getNativePKSettlement(flow, selfID, petID, storyID)
				if readErr == nil {
					break
				}
			}
			if readErr != nil {
				return fmt.Errorf("PK结算已提交，结果未确认；请查询战报后再处理: %w", readErr)
			}
		}
		state.Submitted = true
		raw, readErr = json.Marshal(map[string]any{"data": map[string]any{"operation": "pk.settle", "response": state}})
		return readErr
	})
	return
}
