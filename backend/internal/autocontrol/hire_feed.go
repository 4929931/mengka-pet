package autocontrol

import (
	"context"
	"fmt"
	"qq-pet/backend/internal/mokant"
)

func (s *Scheduler) feedHiredFriend(ctx context.Context, bindingID, selfID int64, ownPet, story string, target mokant.HireTarget) {
	enabled := func(call context.Context) bool {
		var on bool
		err := s.db.QueryRowContext(call, `SELECT w.enabled FROM pet_daily_welfare w JOIN qq_bindings b ON b.id=w.qq_binding_id WHERE w.qq_binding_id=? AND w.task=? AND b.manual_offline=0`, bindingID, hireFeedKey).Scan(&on)
		return err == nil && on && !s.quietNow(call, bindingID)
	}
	if !target.Valid() || story == "" || !enabled(ctx) {
		return
	}
	flow, release, err := s.client.AcquirePetStateFlow(ctx, selfID)
	if err != nil {
		return
	}
	defer release()
	flow = mokant.WithActionGuard(flow, bindingID, enabled)
	before, err := s.client.GetNativeCareState(flow, selfID, target.PetID)
	if err != nil || before.Hunger >= 80 {
		return
	}
	inventory, err := s.client.GetFeedTimesInfo(flow, selfID, ownPet)
	if err != nil {
		return
	}
	food := findItemID(inventory, "饼干", "food_id")
	stock, known := findItemStockByID(inventory, food, "food_id")
	if mokant.PetOperationResponse(inventory, "food.catalog") != nil {
		restocked, buyErr := s.restockNormalizedFood(flow, bindingID, selfID, ownPet, food, inventory)
		if buyErr != nil {
			s.record(bindingID, hireFeedKey, "work", target.UIN, false, "雇佣后喂食补货失败或待确认", buyErr.Error())
			return
		}
		if restocked {
			stock, known = 10, true
			s.record(bindingID, "buy_food", "work", "饼干", true, "雇佣后喂食已自动购买 10 个饼干，库存已确认", "")
		}
	}
	if food == "" || !known || stock <= 0 {
		s.record(bindingID, hireFeedKey, "work", target.UIN, false, "库存饼干不足，已跳过雇佣后喂食", "")
		return
	}
	limit := int64(10)
	if stock < limit {
		limit = stock
	}
	for i := int64(0); i < limit; i++ {
		before, e := s.client.GetNativeCareState(flow, selfID, target.PetID)
		if e != nil || before.Hunger >= 80 {
			return
		}
		resource := fmt.Sprintf("%s:%s:%d", story, target.PetID, i)
		reserved, e := s.reserveProtocol(flow, bindingID, hireFeedKey, resource)
		if e != nil || !reserved {
			return
		}
		_, e = s.client.FeedFriendPet(flow, selfID, target.UIN, target.PetID, food, 0)
		if e == nil {
			after, readErr := s.client.GetNativeCareState(flow, selfID, target.PetID)
			e = readErr
			if e == nil && after.Hunger <= before.Hunger {
				e = fmt.Errorf("喂食后好友体力未确认提升")
			}
		}
		s.finishProtocol(flow, bindingID, hireFeedKey, resource, e)
		if e != nil {
			s.record(bindingID, hireFeedKey, "work", target.UIN, false, "雇佣后喂食结果待确认，已停止重复消耗", e.Error())
			return
		}
		s.record(bindingID, hireFeedKey, "work", target.UIN, true, "已使用一块库存饼干，复查好友体力提升", "")
	}
}
