package autocontrol

import (
	"errors"
	"testing"

	"qq-pet/backend/internal/mokant"
)

func TestCareRestockUncertainOrderSurvivesRestart(t *testing.T) {
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001')`); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{db: db}
	writes := 0
	stock := int64(0)
	read := func() (int64, bool) { return stock, true }
	buy := func() error { writes++; return errors.New("lost response") }
	if ok, err := s.restockEmptyCareItem(t.Context(), 1, "food", "biscuit", stock, read, buy); ok || err == nil {
		t.Fatal("uncertain order counted as success")
	}
	s = &Scheduler{db: db}
	if ok, err := s.restockEmptyCareItem(t.Context(), 1, "food", "biscuit", stock, read, buy); ok || err == nil || writes != 1 {
		t.Fatal("repeated uncertain order after restart")
	}
	stock = 10
	if _, err := s.restockEmptyCareItem(t.Context(), 1, "food", "biscuit", stock, read, buy); err != nil {
		t.Fatal(err)
	}
	stock = 0
	buy = func() error { writes++; stock = 10; return nil }
	if ok, err := s.restockEmptyCareItem(t.Context(), 1, "food", "biscuit", stock, read, buy); !ok || err != nil || writes != 2 {
		t.Fatalf("confirmed stock should allow next restock: %v %v writes=%d", ok, err, writes)
	}
}

func TestCareRestockExplicitRejectionCanRetry(t *testing.T) {
	db := newPokeWaitTestDB(t)
	if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001')`); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{db: db}
	stock := int64(0)
	read := func() (int64, bool) { return stock, true }
	denial := &mokant.ActionError{Code: 1000214, Message: "金币不足"}
	if ok, err := s.restockEmptyCareItem(t.Context(), 1, "bath", "soap", 0, read, func() error { return denial }); ok || !errors.Is(err, denial) {
		t.Fatal("node rejection hidden")
	}
	if ok, err := s.restockEmptyCareItem(t.Context(), 1, "bath", "soap", 0, read, func() error { stock = 10; return nil }); !ok || err != nil {
		t.Fatalf("retry after explicit rejection: %v %v", ok, err)
	}
}

func TestCareRestockUnknownInventoryDoesNotPurchase(t *testing.T) {
	s := &Scheduler{}
	for _, test := range []struct {
		name string
		run  func() (bool, error)
	}{
		{"food", func() (bool, error) {
			return s.restockNormalizedFood(t.Context(), 1, 10001, "pet", "biscuit", []byte(`{"data":{"operation":"food.catalog","response":{"foods":[{"name":"饼干","food_id":"biscuit"}]}}}`))
		}},
		{"bath", func() (bool, error) {
			return s.restockNormalizedBath(t.Context(), 1, 10001, "pet", "soap", []byte(`{"data":{"operation":"bath.inventory","response":[{"item_id":"soap"}]}}`))
		}},
		{"unsupported food", func() (bool, error) {
			return s.restockNormalizedFood(t.Context(), 1, 10001, "pet", "other", []byte(`{"data":{"operation":"food.catalog","response":{"foods":[{"name":"其他食物","food_id":"other","balance":0}]}}}`))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// No client or database: reaching a purchase would panic.
			if ok, err := test.run(); ok || err == nil {
				t.Fatalf("unknown inventory or product permitted purchase: %v %v", ok, err)
			}
		})
	}
}

func TestNormalizedCareRestockUsesSelectedProductAndChecksInventory(t *testing.T) {
	for _, kind := range []string{"food", "bath"} {
		t.Run(kind, func(t *testing.T) {
			stock, writes := int64(0), 0
			client := newFriendCareTestClient(t, func(operation string, request map[string]any) (any, error) {
				switch operation {
				case "food.catalog":
					return map[string]any{"biscuit_count": stock, "foods": []any{map[string]any{"name": "饼干", "food_id": "biscuit", "balance": stock}}}, nil
				case "bath.inventory":
					if stock == 0 {
						return []any{}, nil
					}
					return []any{map[string]any{"item_id": "soap", "count": stock}}, nil
				case "food.buy", "bath.buy":
					if operation != kind+".buy" || request["count"] != float64(10) {
						t.Error("wrong purchase", operation, request)
					}
					if kind == "bath" && request["item_id"] != "soap" {
						t.Error("wrong selected item", request)
					}
					writes++
					stock = 10
					return map[string]any{"submitted": true}, nil
				}
				t.Errorf("unexpected %s", operation)
				return nil, nil
			}, "food.catalog", "food.buy", "bath.inventory", "bath.buy")
			db := newPokeWaitTestDB(t)
			if _, err := db.Exec(`INSERT INTO qq_bindings(id,qq_number) VALUES(1,'10001')`); err != nil {
				t.Fatal(err)
			}
			s := &Scheduler{db: db, client: client}
			for i := 0; i < 2; i++ {
				var ok bool
				var err error
				if kind == "food" {
					inventory, e := client.GetFeedTimesInfo(t.Context(), 10001, "pet")
					if e != nil {
						t.Fatal(e)
					}
					ok, err = s.restockNormalizedFood(t.Context(), 1, 10001, "pet", "biscuit", inventory)
				} else {
					inventory, e := client.GetPetBathInventory(t.Context(), 10001)
					if e != nil {
						t.Fatal(e)
					}
					ok, err = s.restockNormalizedBath(t.Context(), 1, 10001, "pet", "soap", inventory)
				}
				if err != nil || ok != (i == 0) {
					t.Fatalf("restock %d: %v %v", i, ok, err)
				}
			}
			if writes != 1 {
				t.Fatalf("purchase count %d", writes)
			}
		})
	}
}
