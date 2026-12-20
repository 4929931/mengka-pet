package autocontrol

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
)

func (s *Scheduler) RunWelfareOnce(parent context.Context, bindingID int64, qq, key string) (WelfareState, error) {
	ctx, cancel := context.WithTimeout(parent, welfareRunTimeout)
	defer cancel()
	cfg, err := LoadConfig(ctx, s.db, bindingID)
	if err != nil {
		return WelfareState{}, err
	}
	now := timeutil.Current()
	state, err := loadWelfareAt(ctx, s.db, bindingID, cfg, now)
	if err != nil {
		return state, err
	}
	for index, item := range state.Items {
		if item.Key != key {
			continue
		}
		if item.CanCheck {
			if _, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
				return state, err
			}
			result := s.checkAdMilk(ctx, bindingID, mustInt64(qq))
			item.Status, item.Message = result.status, result.message
			state.Items[index] = item
			state.Receipt = &item
			return state, nil
		}
		if !item.Available || (key == workAdKey && item.storyID == "") {
			return state, nil
		}
		item.Enabled = true
		if item.Status != "idle" && !item.due(now) {
			return state, nil
		}
		if _, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
			return state, err
		}
		if err := s.executeWelfare(ctx, bindingID, qq, state.Date, item, true); err != nil {
			return state, err
		}
		readCtx, finish := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer finish()
		updated, err := LoadWelfare(readCtx, s.db, bindingID, cfg)
		if err != nil || key != workAdKey {
			return updated, err
		}
		err = s.db.QueryRowContext(readCtx, `SELECT status,message,last_run_at FROM pet_work_ad_claims
			WHERE qq_binding_id=? AND story_id=?`, bindingID, item.storyID).
			Scan(&item.Status, &item.Message, &item.LastRunAt)
		if errors.Is(err, sql.ErrNoRows) {
			return updated, nil
		}
		if err == nil {
			updated.Receipt = &item
		}
		return updated, err
	}
	return state, ErrUnknownSwitch
}

type ManualFriendResult struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Coins   string `json:"coins,omitempty"`
}

func (s *Scheduler) manualGuard(ctx context.Context, bindingID int64, qq, friend string, feature friendlibrary.Feature) context.Context {
	return mokant.WithActionGuard(ctx, bindingID, func(check context.Context) bool {
		if _, err := s.checkBindingReady(check, bindingID, qq); err != nil {
			return false
		}
		if friend == "" {
			return true
		}
		_, allowed, err := friendlibrary.Allowed(check, s.db, bindingID, friend, feature)
		return err == nil && allowed
	})
}

func (s *Scheduler) TouchFriendOnce(ctx context.Context, bindingID int64, qq, friend string) (ManualFriendResult, error) {
	if _, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
		return ManualFriendResult{}, err
	}
	measurement, touched, _, err := s.touchLibraryFriendMeasured(ctx, bindingID, mustInt64(qq), friend, func(action context.Context) context.Context {
		return s.manualGuard(action, bindingID, qq, friend, friendlibrary.Touch)
	})
	if err != nil {
		return ManualFriendResult{}, err
	}
	if !touched {
		return ManualFriendResult{Status: "waiting", Message: "好友库中没有符合条件的火花好友宠物"}, nil
	}
	return ManualFriendResult{Status: "confirmed", Message: measurement.BalanceMessage()}, nil
}

func (s *Scheduler) ClaimCoinBagOnce(ctx context.Context, bindingID int64, qq, friend string) (ManualFriendResult, error) {
	if _, err := s.checkBindingReady(ctx, bindingID, qq); err != nil {
		return ManualFriendResult{}, err
	}
	selfID := mustInt64(qq)
	var result ManualFriendResult
	err := s.client.WithPetStateFlow(ctx, selfID, func(flow context.Context) error {
		myPetID := s.petID(flow, selfID)
		if myPetID == "" {
			return errors.New("未能读取自己的宠物 ID")
		}
		targetID, action := myPetID, "coin_bag_self"
		if friend != "" {
			entry, allowed, err := friendlibrary.Allowed(flow, s.db, bindingID, friend, friendlibrary.CoinBag)
			if err != nil {
				return err
			}
			if !allowed {
				return errors.New("请刷新好友库并选择已有宠物 ID 的好友")
			}
			targetID, action = entry.PetID, "coin_bag_friend"
		}
		bag, err := s.readCoinBag(flow, selfID, targetID)
		if err != nil {
			return err
		}
		result = ManualFriendResult{Status: "waiting", Message: "当前没有可领取的金币福袋"}
		if !canClaimCoinBag(bag) {
			return nil
		}
		raw, err := s.claimCoinBagOnce(s.manualGuard(flow, bindingID, qq, friend, friendlibrary.CoinBag), bindingID, selfID, myPetID, bag.CoinbagID)
		if isExpectedBusinessError(err, 135091, 135092, 135096, 135097) {
			return nil
		}
		if isExpectedBusinessError(err, 135098) {
			result = ManualFriendResult{Status: "waiting", Message: "已达今日福袋领取上限"}
			return nil
		}
		if err != nil {
			return err
		}
		coins := coinsFromSnatchResult(raw, myPetID)
		result = ManualFriendResult{Status: "submitted", Message: "领取已提交，请核对金币到账"}
		if coins != "" {
			result = ManualFriendResult{Status: "confirmed", Message: "福袋已领取，金币 +" + coins, Coins: coins}
		}
		s.record(bindingID, action, friend, "", coins != "", result.Message, string(raw))
		return nil
	})
	return result, err
}
