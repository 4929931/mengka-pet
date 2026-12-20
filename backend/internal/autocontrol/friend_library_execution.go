package autocontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
)

// Current membership is checked again after inspection, because a manual
// refresh may remove the friend while the request is in flight. Neither the
// inspection nor the result writes to the fixed library.
func (s *Scheduler) touchLibraryFriend(ctx context.Context, bindingID, selfID int64, qq string) (touched, skipped bool) {
	touched, skipped, _ = s.touchLibraryFriendResult(ctx, bindingID, selfID, qq)
	return
}

func (s *Scheduler) touchLibraryFriendResult(ctx context.Context, bindingID, selfID int64, qq string) (touched, skipped bool, resultErr error) {
	return s.touchLibraryFriendGuarded(ctx, bindingID, selfID, qq, func(ctx context.Context) context.Context {
		return s.guard(ctx, bindingID, friendTouch)
	})
}

func (s *Scheduler) touchLibraryFriendGuarded(ctx context.Context, bindingID, selfID int64, qq string, guard func(context.Context) context.Context) (touched, skipped bool, resultErr error) {
	_, touched, skipped, resultErr = s.touchLibraryFriendMeasured(ctx, bindingID, selfID, qq, guard)
	return
}

func (s *Scheduler) touchLibraryFriendMeasured(ctx context.Context, bindingID, selfID int64, qq string, guard func(context.Context) context.Context) (measurement mokant.TouchFriendResult, touched, skipped bool, resultErr error) {
	if _, allowed, err := friendlibrary.Allowed(ctx, s.db, bindingID, qq, friendlibrary.Touch); err != nil || !allowed {
		return measurement, false, true, err
	}
	petID, hasPet, recognized, _, err := s.client.InspectFriendPet(ctx, selfID, qq)
	if err != nil || !recognized || !hasPet || petID == "" {
		if err == nil && (!recognized || (hasPet && petID == "")) {
			err = errors.New("好友宠物状态未识别")
		}
		message := "好友未发现宠物"
		if err != nil {
			message = err.Error()
		}
		s.record(bindingID, "touch_friend", qq, "", false, "摸一摸跳过好友 "+qq+"："+message, message)
		return measurement, false, true, err
	}
	if _, allowed, err := friendlibrary.Allowed(ctx, s.db, bindingID, qq, friendlibrary.Touch); err != nil || !allowed {
		return measurement, false, true, err
	}
	result, err := s.client.TouchFriendPetCoins(guard(ctx), selfID, qq, petID, s.petID(ctx, selfID))
	if err != nil {
		if errors.Is(err, mokant.ErrActionNotSent) {
			return result, false, false, err
		}
		s.record(bindingID, "touch_friend", qq, "", false, fmt.Sprintf("摸好友 %s 失败", qq), errorText(err))
		return result, false, false, err
	}
	detail, _ := json.Marshal(map[string]any{"friend_uin": qq, "coins_before": result.CoinsBefore, "coins_after": result.CoinsAfter, "coins_delta": result.CoinsDelta, "balance_checked": result.BalanceChecked, "balance_error": result.BalanceError})
	s.record(bindingID, "touch_friend", qq, "", true, fmt.Sprintf("好友 %s：%s", qq, result.BalanceMessage()), string(detail))
	return result, true, false, nil
}
