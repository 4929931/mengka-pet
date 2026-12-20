package autocontrol

import (
	"context"
	"errors"
	"fmt"

	"qq-pet/backend/internal/mokant"
)

// Keep uncertain orders across restarts. Only confirmed stock permits another purchase.
func (s *Scheduler) restockEmptyCareItem(ctx context.Context, bindingID int64, kind, itemID string, stock int64, read func() (int64, bool), buy func() error) (bool, error) {
	task := "care_restock_" + kind
	clear := func() error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND resource_id=?`, bindingID, task, itemID)
		return err
	}
	if stock > 0 {
		return false, clear()
	}
	if stock < 0 || itemID == "" {
		return false, fmt.Errorf("道具库存未确认，未购买")
	}
	reserved, err := s.reserveProtocol(ctx, bindingID, task, itemID)
	if err != nil {
		return false, err
	}
	if !reserved {
		return false, fmt.Errorf("补货订单待确认，暂停重复购买")
	}
	err = buy()
	if after, known := read(); known && after > 0 {
		if e := clear(); e != nil {
			return false, e
		}
		return true, nil
	}
	var denial *mokant.ActionError
	if errors.Is(err, mokant.ErrActionNotSent) || errors.As(err, &denial) {
		if e := clear(); e != nil {
			return false, e
		}
		return false, err
	}
	return false, fmt.Errorf("补货订单结果待确认，暂停重复购买")
}

func (s *Scheduler) restockNormalizedFood(ctx context.Context, bindingID, selfID int64, petID, foodID string, inventory []byte) (bool, error) {
	// The purchase API buys biscuits only; never substitute for a selected food.
	if findItemID(inventory, "饼干", "food_id") != foodID || foodID == "" {
		stock, known := findItemStockByID(inventory, foodID, "food_id")
		if known && stock > 0 {
			return false, nil
		}
		return false, fmt.Errorf("所选食物尚无可用的购买接口")
	}
	stock, known := mokant.BiscuitStock(inventory)
	if !known {
		return false, fmt.Errorf("饼干库存未确认，未购买")
	}
	return s.restockEmptyCareItem(ctx, bindingID, "food", foodID, stock, func() (int64, bool) {
		updated, err := s.client.GetFeedTimesInfo(ctx, selfID, petID)
		if err != nil {
			return 0, false
		}
		return mokant.BiscuitStock(updated)
	}, func() error {
		_, err := s.client.BuyPetFood(ctx, selfID, 10)
		return err
	})
}

func (s *Scheduler) restockNormalizedBath(ctx context.Context, bindingID, selfID int64, petID, itemID string, inventory []byte) (bool, error) {
	stock, known := mokant.BathStock(inventory, itemID)
	if !known {
		return false, fmt.Errorf("洗护库存未确认，未购买")
	}
	return s.restockEmptyCareItem(ctx, bindingID, "bath", itemID, stock, func() (int64, bool) {
		updated, err := s.client.GetPetBathInventory(ctx, selfID)
		if err != nil {
			return 0, false
		}
		return mokant.BathStock(updated, itemID)
	}, func() error {
		_, err := s.client.BuyPetBathItem(ctx, selfID, petID, itemID, 10)
		return err
	})
}
