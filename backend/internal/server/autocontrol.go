package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/response"
)

func autoControlInventoryHandler(db database.Store, client *mokant.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		selfID, err := verifyQQAccess(r, db)
		if err != nil {
			writeQQAccessError(w, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if r.URL.Query().Get("boost") == "1" {
			user, _ := auth.UserFromContext(r.Context())
			identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID)
			if err != nil {
				writePetReadError(w, err, "加成道具库存")
				return
			}
			stock, failures := client.GetBoostInventory(ctx, selfID, identity.ID)
			response.JSON(w, http.StatusOK, 0, "ok", map[string]any{"stock": stock, "errors": failures})
			return
		}
		var bath, bathCatalog, foodShop json.RawMessage
		var bathErr, bathCatalogErr, foodShopErr error
		var reads sync.WaitGroup
		reads.Add(3)
		go func() { defer reads.Done(); bath, bathErr = client.GetPetBathInventory(ctx, selfID) }()
		go func() { defer reads.Done(); bathCatalog, bathCatalogErr = client.GetPetBathCatalog(ctx, selfID) }()
		go func() { defer reads.Done(); foodShop, foodShopErr = client.GetPetFoodCatalog(ctx, selfID) }()
		reads.Wait()
		if foodShopErr != nil || bathErr != nil || bathCatalogErr != nil {
			writePetReadError(w, errors.Join(foodShopErr, bathErr, bathCatalogErr), "宠物库存")
			return
		}
		foodInventory := unwrapPetInventory(foodShop, "food.catalog")
		if mokant.PetOperationResponse(foodShop, "food.catalog") == nil {
			user, _ := auth.UserFromContext(r.Context())
			if identity, err := ensurePetIdentity(ctx, db, client, user.ID, strconv.FormatInt(selfID, 10), selfID); err == nil {
				if feed, err := client.GetFeedTimesInfo(ctx, selfID, identity.ID); err == nil {
					foodInventory = unwrapPetInventory(feed, "food.catalog")
				}
			}
		}
		response.JSON(w, http.StatusOK, 0, "ok", map[string]any{
			"food_inventory": foodInventory,
			"food_shop":      unwrapPetInventory(foodShop, "food.catalog"),
			"bath_inventory": unwrapPetInventory(bath, "bath.inventory"),
			"bath_catalog":   unwrapPetInventory(bathCatalog, "bath.catalog"),
		})
	}
}

func unwrapPetInventory(raw []byte, operation string) any {
	if current := mokant.PetOperationResponse(raw, operation); current != nil {
		raw = current
	}
	var result any
	_ = json.Unmarshal(raw, &result)
	return result
}

func autoControlConfigHandler(db database.Store, update bool, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		if !update {
			config, loadErr := autocontrol.LoadConfig(r.Context(), db, bindingID)
			if loadErr != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "自动控制配置读取失败", nil)
				return
			}
			response.JSON(w, http.StatusOK, 0, "ok", config)
			return
		}
		var config autocontrol.Config
		if json.NewDecoder(r.Body).Decode(&config) != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "自动控制配置不合法", nil)
			return
		}
		save := autocontrol.SaveConfig
		if r.URL.Query().Get("preserve_switches") == "1" {
			save = autocontrol.SaveConfigSettings
		}
		if err := save(r.Context(), db, bindingID, config); err != nil {
			response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
			return
		}
		savedConfig, err := autocontrol.LoadConfig(r.Context(), db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动控制配置读取失败", nil)
			return
		}
		if scheduler != nil {
			qq := strings.TrimSpace(r.PathValue("qq"))
			// 总开关或任一独立子功能开启时保持 worker 运行；统一用判定函数，避免漏列本人喂食/洗护。
			if savedConfig.Enabled || autocontrol.HasAnyIndependentFeature(savedConfig) {
				scheduler.StartBinding(context.Background(), bindingID, qq)
			} else {
				scheduler.StopBinding(bindingID)
			}
			// 配置保存后立即触发一次福袋检查，避免已运行的 worker 等待 60s 轮询。
			scheduler.NotifyCoinBag(bindingID)
		}
		response.JSON(w, http.StatusOK, 0, "自动控制配置已保存", savedConfig)
	}
}

func autoControlSwitchHandler(db database.Store, scheduler *autocontrol.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		var input struct {
			Field   string `json:"field"`
			Enabled *bool  `json:"enabled"`
		}
		body := http.MaxBytesReader(w, r.Body, 2048)
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || input.Enabled == nil {
			response.JSON(w, http.StatusBadRequest, 4003, "自动控制开关配置不合法", nil)
			return
		}
		if err := autocontrol.SaveSwitch(r.Context(), db, bindingID, input.Field, *input.Enabled); err != nil {
			if errors.Is(err, autocontrol.ErrUnknownSwitch) {
				response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
			} else {
				response.JSON(w, http.StatusInternalServerError, 9002, "开关保存失败，请重试", nil)
			}
			return
		}
		if scheduler != nil {
			if cfg, err := autocontrol.LoadConfig(r.Context(), db, bindingID); err == nil {
				if cfg.Enabled || autocontrol.HasAnyIndependentFeature(cfg) {
					scheduler.StartBinding(context.Background(), bindingID, strings.TrimSpace(r.PathValue("qq")))
				} else {
					scheduler.StopBinding(bindingID)
				}
				if *input.Enabled && (input.Field == "auto_coin_bag_self_enabled" || input.Field == "auto_coin_bag_friend_enabled") {
					scheduler.NotifyCoinBag(bindingID)
				}
			}
		}
		response.JSON(w, http.StatusOK, 0, "开关已保存", map[string]bool{"enabled": *input.Enabled})
	}
}

func autoControlStateHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		state, err := autocontrol.LoadState(r.Context(), db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动控制状态读取失败", nil)
			return
		}
		state.StartProtection, err = autocontrol.LoadActivityStartProtection(r.Context(), db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "活动启动保护状态读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", state)
	}
}

func autoControlLogsHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit < 1 || limit > 100 {
			limit = 20
		}
		var logs []autocontrol.Log
		if r.URL.Query().Get("scope") == "summary" {
			before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
			logs, err = autocontrol.LoadExecutionLogs(r.Context(), db, bindingID, limit, before)
		} else {
			logs, err = autocontrol.LoadLogs(r.Context(), db, bindingID, limit)
		}
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动控制日志读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", logs)
	}
}

func userBindingID(r *http.Request, db database.Store, userID int64) (int64, error) {
	qq := strings.TrimSpace(r.PathValue("qq"))
	if !validQQ(qq) {
		return 0, errors.New("invalid_qq")
	}
	var bindingID int64
	err := db.QueryRowContext(r.Context(), "SELECT id FROM qq_bindings WHERE qq_number = ? AND user_id = ?", qq, userID).Scan(&bindingID)
	return bindingID, err
}

func writeAutoControlBindingError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		response.JSON(w, http.StatusNotFound, 4004, "该账号未绑定到当前用户", nil)
		return
	}
	if err.Error() == "invalid_qq" {
		response.JSON(w, http.StatusBadRequest, 4003, "账号不合法", nil)
		return
	}
	response.JSON(w, http.StatusInternalServerError, 9002, "账号绑定校验失败", nil)
}

func autoControlResetDailyPlanHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, http.StatusUnauthorized, 1001, "请先登录", nil)
			return
		}
		bindingID, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		if err := autocontrol.ResetDailyPlan(r.Context(), db, bindingID); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "每日计划重置失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "每日活动计划已清空，当日执行统计保留", nil)
	}
}
