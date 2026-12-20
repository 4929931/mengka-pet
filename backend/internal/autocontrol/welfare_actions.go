package autocontrol

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"qq-pet/backend/internal/mokant"
)

func welfareWriteFailure(name string, err error) welfareResult {
	if errors.Is(err, mokant.ErrActionNotSent) {
		return welfareResult{}
	}
	if result := welfareReadFailure(name, err); result.status == "unavailable" {
		return result
	}
	var denial *mokant.ActionError
	if errors.As(err, &denial) && denial.Code > 0 {
		return welfareResult{"failed", name + "提交被节点拒绝：" + denial.Error()}
	}
	return welfareResult{"unknown", name + "结果未确认，请在游戏中查看，今天不再重复提交"}
}

func (s *Scheduler) welfarePetID(ctx context.Context, bindingID, selfID int64) string {
	var petID string
	err := s.db.QueryRowContext(ctx, "SELECT pet_id FROM pet_profiles WHERE qq_binding_id=?", bindingID).Scan(&petID)
	if err != nil || strings.TrimSpace(petID) == "" {
		petID = s.petID(ctx, selfID)
	}
	return strings.TrimSpace(petID)
}

func (s *Scheduler) runDailyEntryCookie(ctx context.Context, bindingID, selfID int64, guard func(context.Context) bool) welfareResult {
	const name = "每日入口饼干"
	petID := s.welfarePetID(ctx, bindingID, selfID)
	if petID == "" {
		return welfareResult{"waiting", "暂未读取到宠物资料，稍后复查"}
	}
	receipt, err := s.client.ClaimDailyEntryCookie(mokant.WithActionGuard(ctx, bindingID, guard), selfID, petID)
	if err != nil {
		return welfareWriteFailure(name, err)
	}
	if receipt.Already {
		return welfareResult{"claimed", name + "今日已领取"}
	}
	return welfareResult{"claimed", fmt.Sprintf("%s领取成功，当前库存 %d", name, receipt.Stock)}
}

func (s *Scheduler) runFreeMilk(ctx context.Context, bindingID, selfID int64, guard func(context.Context) bool) welfareResult {
	const name = "免费高钙奶"
	petID := s.welfarePetID(ctx, bindingID, selfID)
	if petID == "" {
		return welfareResult{"waiting", "暂未读取到宠物资料，稍后复查"}
	}
	state, err := s.client.GetFreeMilkState(ctx, selfID, petID)
	if err != nil {
		return welfareReadFailure(name, err)
	}
	if state.Claimed {
		return welfareResult{"claimed", name + "今日已领取"}
	}
	if !state.Eligible {
		return welfareResult{"waiting", name + "暂不可领取，稍后复查"}
	}
	confirmed, err := s.client.ClaimFreeMilk(mokant.WithActionGuard(ctx, bindingID, guard), selfID, state)
	if errors.Is(err, mokant.ErrActionNotSent) {
		return welfareResult{}
	}
	if confirmed {
		return welfareResult{"claimed", name + "领取成功"}
	}
	if after, readErr := s.client.GetFreeMilkState(ctx, selfID, petID); readErr == nil && after.Claimed {
		return welfareResult{"claimed", name + "领取成功"}
	}
	return welfareWriteFailure(name, err)
}

func (s *Scheduler) checkAdMilk(ctx context.Context, bindingID, selfID int64) welfareResult {
	const name = "广告高钙奶"
	petID := s.welfarePetID(ctx, bindingID, selfID)
	if petID == "" {
		return welfareResult{"waiting", "暂未读取到宠物资料，稍后复查"}
	}
	state, err := s.client.GetAdMilkState(ctx, selfID, petID)
	if err != nil {
		return welfareReadFailure(name, err)
	}
	reward := name
	if state.RewardQuantity > 0 {
		reward = fmt.Sprintf("%s（%d 杯）", name, state.RewardQuantity)
	}
	if state.Claimed {
		return welfareResult{"claimed", reward + "今日已领取"}
	}
	if state.Eligible {
		return welfareResult{"waiting", reward + "可领取，请在 QQ 宠物内观看广告"}
	}
	return welfareResult{"waiting", "广告高钙奶暂不可领取"}
}

func (s *Scheduler) runDailyShare(ctx context.Context, selfID int64) welfareResult {
	panel, err := s.client.GetDailySharePanel(ctx, selfID)
	if err != nil {
		return welfareReadFailure("每日分享面板", err)
	}
	switch panel.ButtonStatus {
	case 3:
		return welfareResult{"claimed", "每日分享金币今日已领取"}
	case 1:
		return s.claimDailyShare(ctx, selfID)
	case 0:
		// Continue with the current panel key.
	default:
		return welfareResult{"waiting", "分享面板暂未开放"}
	}

	if panel.ShareKey == "" {
		return welfareReadFailure("每日分享面板", nil)
	}
	ark, err := s.client.GetDailyShareArk(ctx, selfID, panel.ShareKey)
	if err != nil {
		return welfareReadFailure("分享卡片", err)
	}
	if _, err := s.client.SendFriendArk(ctx, selfID, s.resolveProtocolFor(selfID), selfID, ark.Card); err != nil {
		return welfareWriteFailure("分享卡片发送", err)
	}
	panel, err = s.client.ReportDailyShare(ctx, selfID, ark.ShareToken)
	if err != nil {
		return welfareResult{"unknown", "卡片已发送，分享上报结果未确认，今日不再重复发送"}
	}
	switch panel.ButtonStatus {
	case 3:
		return welfareResult{"claimed", "每日分享金币今日已领取"}
	case 1:
		return s.claimDailyShare(ctx, selfID)
	default:
		return welfareResult{"unknown", "卡片已发送，节点未确认分享完成，今日不再重复发送"}
	}
}

func (s *Scheduler) claimDailyShare(ctx context.Context, selfID int64) welfareResult {
	err := s.client.ClaimDailyShare(ctx, selfID)
	if errors.Is(err, mokant.ErrActionNotSent) {
		return welfareResult{}
	}
	// Re-read even after a lost reply: never resend the card or claim merely
	// because the transport did not deliver a receipt.
	panel, readErr := s.client.GetDailySharePanel(ctx, selfID)
	if readErr == nil && panel.ButtonStatus == 3 {
		return welfareResult{"claimed", "每日分享金币已自动领取，服务端面板已确认"}
	}
	if err != nil {
		return welfareWriteFailure("每日分享金币领取", err)
	}
	if readErr != nil {
		return welfareResult{"unknown", "领取已提交，复查失败：" + readErr.Error() + "；今日不重复提交，请在游戏中核实"}
	}
	return welfareResult{"unknown", "领取已提交，服务端尚未确认金币领取完成；今日不重复提交，请在游戏中核实"}
}

func (s *Scheduler) runAdMilk(ctx context.Context, bindingID, selfID int64, guard func(context.Context) bool) welfareResult {
	petID := s.welfarePetID(ctx, bindingID, selfID)
	if petID == "" {
		return welfareResult{"waiting", "暂未读取到宠物资料，稍后复查"}
	}
	receipt, err := s.client.ClaimAdMilk(mokant.WithActionGuard(ctx, bindingID, guard), selfID, petID)
	if err != nil {
		return welfareWriteFailure("广告高钙奶", err)
	}
	if receipt.Already {
		return welfareResult{"claimed", "广告高钙奶今日已领取"}
	}
	return welfareResult{"claimed", fmt.Sprintf("广告高钙奶领取成功，库存 %d → %d（+3 杯）", receipt.StockBefore, receipt.StockAfter)}
}
