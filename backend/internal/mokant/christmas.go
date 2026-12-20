package mokant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
)

// ChristmasActivityID identifies the event, never an account or share credential.
const ChristmasActivityID = "sign_share_wcnd4bxy"
const ChristmasEventEnd int64 = 1798473600

type ChristmasReward struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}
type ChristmasStage struct {
	ID      int64             `json:"id"`
	Energy  int64             `json:"energy"`
	State   int64             `json:"state"` // 0 locked, 1 claimable, 2 claimed
	Rewards []ChristmasReward `json:"rewards"`
}
type ChristmasPanel struct {
	ActivityID     string           `json:"activity_id"`
	Name           string           `json:"name"`
	StartsAt       int64            `json:"starts_at"`
	EndsAt         int64            `json:"ends_at"`
	Energy         int64            `json:"energy"`
	CheckinClaimed bool             `json:"checkin_claimed"`
	ShareState     int64            `json:"share_state"` // 0 unshared, 1 claimable, 2 claimed
	Stages         []ChristmasStage `json:"stages"`
	Active         bool             `json:"active"`
}

func (p ChristmasPanel) Complete() bool {
	if !p.CheckinClaimed || p.ShareState != 2 {
		return false
	}
	for _, s := range p.Stages {
		if s.State == 1 {
			return false
		}
	}
	return true
}

type ChristmasRunResult struct {
	Panel         ChristmasPanel   `json:"panel"`
	Checkin       bool             `json:"checkin"`
	Shared        bool             `json:"shared"`
	ShareClaimed  bool             `json:"share_claimed"`
	ClaimedStages []ChristmasStage `json:"claimed_stages"`
}

func (r ChristmasRunResult) Message() string {
	return fmt.Sprintf("圣诞活动：元气值 %d，今日签到已领取，分享元气值已领取，本次领取 %d 个阶段奖励", r.Panel.Energy, len(r.ClaimedStages))
}
func christmasRequest(target string) []byte {
	b := appendUvarint([]byte{0x0a}, uint64(len(ChristmasActivityID)))
	b = append(b, ChristmasActivityID...)
	if target != "" {
		b = appendUvarint(append(b, 0x12), uint64(len(target)))
		b = append(b, target...)
	}
	return b
}

// Protobuf omits zero-valued scalar fields. Keep malformed present fields invalid.
func christmasNumber(data []byte, number int) int64 {
	for _, f := range readProtoFields(data) {
		if f.number == number {
			return milkNumber(data, number)
		}
	}
	return 0
}
func parseChristmasStages(body []byte, number int) []ChristmasStage {
	stages := make([]ChristmasStage, 0)
	for _, f := range readProtoFields(body) {
		if f.number != number || f.bytes == nil {
			continue
		}
		s := ChristmasStage{ID: milkNumber(f.bytes, 1), Energy: milkNumber(f.bytes, 2), State: christmasNumber(f.bytes, 4), Rewards: []ChristmasReward{}}
		for _, r := range readProtoFields(f.bytes) {
			if r.number == 3 && r.bytes != nil {
				s.Rewards = append(s.Rewards, ChristmasReward{Name: string(milkBytes(r.bytes, 1)), Count: milkNumber(r.bytes, 3)})
			}
		}
		stages = append(stages, s)
	}
	return stages
}
func parseChristmasPanel(body []byte) (ChristmasPanel, error) {
	conf, progress := milkBytes(body, 1), milkBytes(body, 3)
	p := ChristmasPanel{ActivityID: string(milkBytes(conf, 1)), Name: string(milkBytes(conf, 2)), StartsAt: milkNumber(conf, 3), EndsAt: milkNumber(conf, 4), Energy: christmasNumber(progress, 1), CheckinClaimed: milkNumber(progress, 4) == 1, ShareState: christmasNumber(progress, 3), Stages: parseChristmasStages(body, 4)}
	if p.ActivityID != ChristmasActivityID || p.StartsAt <= 0 || p.EndsAt <= p.StartsAt || len(progress) == 0 || len(p.Stages) == 0 || p.ShareState > 2 {
		return p, errors.New("圣诞活动面板缺少有效配置、进度或阶段，未确认领取状态")
	}
	seen := map[int64]bool{}
	for _, s := range p.Stages {
		if s.ID <= 0 || s.Energy <= 0 || s.State < 0 || s.State > 2 || seen[s.ID] {
			return p, fmt.Errorf("圣诞活动阶段状态无效：阶段=%d，所需元气=%d，状态=%d，重复=%t", s.ID, s.Energy, s.State, seen[s.ID])
		}
		seen[s.ID] = true
	}
	now := time.Now().Unix()
	p.Active = now >= p.StartsAt && now < p.EndsAt
	return p, nil
}
func (c *Client) christmasCall(ctx context.Context, selfID int64, command uint32, target string) ([]byte, error) {
	raw, err := c.SendPacket(ctx, selfID, fmt.Sprintf("OidbSvcTrpcTcp.0x%x_1", command), dailyShareOIDB(christmasRequest(target), command, 1), true)
	if err != nil {
		return nil, err
	}
	packet, err := packetPayload(raw)
	if err != nil {
		return nil, err
	}
	return dailyShareResultBody(packet)
}
func (c *Client) GetChristmasPanel(ctx context.Context, selfID int64) (ChristmasPanel, error) {
	body, err := c.christmasCall(ctx, selfID, 0x9fe3, "")
	if err != nil {
		return ChristmasPanel{}, err
	}
	return parseChristmasPanel(body)
}

var christmasRuns sync.Map

// Serializes manual and automatic runs for the same account; waiting respects cancellation.
func (c *Client) RunChristmas(ctx context.Context, selfID int64) (ChristmasRunResult, error) {
	value, _ := christmasRuns.LoadOrStore(selfID, make(chan struct{}, 1))
	gate := value.(chan struct{})
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return ChristmasRunResult{}, ctx.Err()
	}
	return runChristmas(ctx, func(ctx context.Context) (ChristmasPanel, error) { return c.GetChristmasPanel(ctx, selfID) },
		func(ctx context.Context, cmd uint32) ([]byte, error) { return c.christmasCall(ctx, selfID, cmd, "") },
		func(ctx context.Context) error {
			body, err := c.christmasCall(ctx, selfID, 0x9fe6, "")
			if err != nil {
				return err
			}
			card := map[string]any{}
			if err = json.Unmarshal(milkBytes(body, 1), &card); err != nil || len(card) == 0 {
				return errors.New("圣诞分享卡片缺失或无效")
			}
			if _, err = c.SendDailyShareArk(ctx, selfID, selfID, card); err != nil {
				return fmt.Errorf("发送分享卡片给本号失败：%w", err)
			}
			_, err = c.christmasCall(ctx, selfID, 0x9fe7, strconv.FormatInt(selfID, 10))
			return err
		})
}

// Every mutation is followed by a panel read; an accepted packet alone is not success.
func runChristmas(ctx context.Context, read func(context.Context) (ChristmasPanel, error), call func(context.Context, uint32) ([]byte, error), share func(context.Context) error) (r ChristmasRunResult, err error) {
	r.ClaimedStages = []ChristmasStage{}
	r.Panel, err = read(ctx)
	if err != nil {
		return r, fmt.Errorf("查询圣诞活动失败：%w", err)
	}
	if !r.Panel.Active {
		return r, errors.New("圣诞活动尚未开始或已经结束")
	}
	if !r.Panel.CheckinClaimed {
		if _, err = call(ctx, 0x9fe9); err != nil {
			return r, fmt.Errorf("领取今日元气值失败：%w", err)
		}
		r.Panel, err = read(ctx)
		if err != nil {
			return r, fmt.Errorf("签到已提交，复查失败：%w", err)
		}
		if !r.Panel.CheckinClaimed {
			return r, errors.New("签到已提交，服务端尚未确认今日元气值到账")
		}
		r.Checkin = true
	}
	if r.Panel.ShareState == 0 {
		if err = share(ctx); err != nil {
			return r, fmt.Errorf("圣诞活动分享失败：%w", err)
		}
		r.Shared = true
		r.Panel, err = read(ctx)
		if err != nil {
			return r, fmt.Errorf("分享已提交，复查失败：%w", err)
		}
		if r.Panel.ShareState == 0 {
			return r, errors.New("分享已发送，服务端尚未确认分享资格")
		}
	}
	if r.Panel.ShareState == 1 {
		if _, err = call(ctx, 0x9fe8); err != nil {
			return r, fmt.Errorf("领取分享元气值失败：%w", err)
		}
		r.Panel, err = read(ctx)
		if err != nil {
			return r, fmt.Errorf("分享领奖已提交，复查失败：%w", err)
		}
		if r.Panel.ShareState != 2 {
			return r, errors.New("分享领奖已提交，服务端尚未确认元气值到账")
		}
		r.ShareClaimed = true
	}
	pending := map[int64]bool{}
	for _, s := range r.Panel.Stages {
		if s.State == 1 {
			pending[s.ID] = true
		}
	}
	if len(pending) > 0 {
		// 0x9fea without a stage selector claims ALL eligible stages in one request.
		if _, err = call(ctx, 0x9fea); err != nil {
			return r, fmt.Errorf("领取全部阶段奖励失败：%w", err)
		}
		r.Panel, err = read(ctx)
		if err != nil {
			return r, fmt.Errorf("全部阶段领奖已提交，复查失败：%w", err)
		}
		for _, s := range r.Panel.Stages {
			if pending[s.ID] && s.State == 2 {
				r.ClaimedStages = append(r.ClaimedStages, s)
				delete(pending, s.ID)
			}
		}
		if len(pending) > 0 {
			return r, fmt.Errorf("全部阶段领奖已提交，仍有 %d 个阶段未确认到账", len(pending))
		}
	}
	if !r.Panel.Complete() {
		return r, errors.New("圣诞活动尚有未完成的领取步骤")
	}
	return r, nil
}
