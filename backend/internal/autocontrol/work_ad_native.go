package autocontrol

import (
	"context"
	"fmt"
)

func (s *Scheduler) runNativeWorkAd(ctx context.Context, bindingID, selfID int64, story string) welfareResult {
	pet := s.welfarePetID(ctx, bindingID, selfID)
	if pet == "" || story == "" {
		return welfareResult{"waiting", "等待打工结算记录"}
	}
	state, e := s.client.GetWorkAd(ctx, selfID, pet, story, 0)
	if e != nil {
		return welfareReadFailure("打工广告金币", e)
	}
	if state.Claimed {
		return welfareResult{"claimed", "本次打工广告金币已领取"}
	}
	if !state.Available {
		return welfareResult{"waiting", "当前结算无可领取的视频奖励"}
	}
	const task = "work_ad_reward_report"
	ok, e := s.reserveProtocol(ctx, bindingID, task, story)
	if e != nil {
		return welfareReadFailure("广告回执", e)
	}
	if !ok {
		return welfareResult{"unknown", "本次广告已提交或待确认，不重复上报"}
	}
	after, e := s.client.ClaimWorkAd(ctx, selfID, pet, state)
	s.finishProtocol(ctx, bindingID, task, story, e)
	if e != nil {
		return welfareWriteFailure("打工广告金币", e)
	}
	return welfareResult{"claimed", fmt.Sprintf("打工广告奖励确认：%d → %d 金币", state.TotalCoins, after.TotalCoins)}
}
