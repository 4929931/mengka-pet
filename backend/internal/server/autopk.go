package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autopk"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/mokant"
	
	"qq-pet/backend/internal/response"
)

func autoPKConfigHandler(db database.Store, scheduler *autopk.Scheduler, update bool) http.HandlerFunc {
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
			config, err := autopk.LoadConfig(r.Context(), db, bindingID)
			if err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 配置读取失败", nil)
				return
			}
			config.TargetStarts = 10
			response.JSON(w, http.StatusOK, 0, "ok", config)
			return
		}
		var input struct {
			HirePKEnabled      *bool    `json:"hire_pk_enabled"`
			HirePKFriendQQ     *string  `json:"hire_pk_friend_qq"`
			TargetStarts       int64    `json:"target_starts"`
			StartTime          string   `json:"start_time"`
			RecallOnHire       *bool    `json:"recall_on_hire"`
			RecallOnHire75     *bool    `json:"recall_on_hire_75"`
			HireRecallInterval *int64   `json:"hire_recall_interval"`
			OpponentMode       *string  `json:"opponent_mode"`
			OpponentQQ         *string  `json:"opponent_qq"`
			OpponentWhitelist  []string `json:"opponent_whitelist"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			response.JSON(w, http.StatusBadRequest, 4003, "自动 PK 配置不合法", nil)
			return
		}
		config, err := autopk.LoadConfig(r.Context(), db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 配置读取失败", nil)
			return
		}

		config.TargetStarts = 10
		if strings.TrimSpace(input.StartTime) != "" {
			config.StartTime = autopk.NormalizeStartTime(input.StartTime)
		}

		if input.RecallOnHire != nil {
			config.RecallOnHire = *input.RecallOnHire
		}
		if input.RecallOnHire75 != nil {
			config.RecallOnHire75 = *input.RecallOnHire75
		}

		if input.HireRecallInterval != nil {
			config.HireRecallInterval = autopk.ClampHireRecallSeconds(*input.HireRecallInterval)
		}
		if input.OpponentMode != nil {
			config.OpponentMode = autopk.NormalizeOpponentMode(strings.ReplaceAll(*input.OpponentMode, "weaker", "lower"))
		}
		if input.OpponentQQ != nil {
 config.OpponentWhitelist = autopk.NormalizeOpponentWhitelist([]string{*input.OpponentQQ})
}
		if input.OpponentWhitelist != nil {
			config.OpponentWhitelist = autopk.NormalizeOpponentWhitelist(input.OpponentWhitelist)
		}
		if input.HirePKEnabled != nil {
			config.HirePKEnabled = *input.HirePKEnabled
		}
		if input.HirePKFriendQQ != nil {
			config.HirePKFriendQQ = strings.TrimSpace(*input.HirePKFriendQQ)
		}
		if config.HirePKEnabled && (!mokant.ValidHirePKQQ(config.HirePKFriendQQ) || config.HirePKFriendQQ == r.PathValue("qq")) {
			response.JSON(w, http.StatusBadRequest, 4003, "请选择要雇佣的好友，不能选择本号", nil)
			return
		}
		if err := autopk.SaveConfig(r.Context(), db, bindingID, config); err != nil {
			response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
			return
		}

		if scheduler != nil {
			scheduler.Reconcile(r.Context(), bindingID, strings.TrimSpace(r.PathValue("qq")))
		}
		config, _ = autopk.LoadConfig(r.Context(), db, bindingID)
		response.JSON(w, http.StatusOK, 0, "自动 PK 配置已保存", config)
	}
}

func autoPKStartHandler(db database.Store, scheduler *autopk.Scheduler) http.HandlerFunc {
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
		if scheduler == nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "自动 PK 调度器未启动", nil)
			return
		}

		if err := scheduler.Enable(r.Context(), bindingID, strings.TrimSpace(r.PathValue("qq"))); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 启动失败", nil)
			return
		}
		state, _ := autopk.LoadState(r.Context(), db, bindingID)
		response.JSON(w, http.StatusOK, 0, "自动 PK 已启动", state)
	}
}

func autoPKStopHandler(db database.Store, scheduler *autopk.Scheduler) http.HandlerFunc {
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
		if scheduler == nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "自动 PK 调度器未启动", nil)
			return
		}
		if err := scheduler.Disable(r.Context(), bindingID, "自动 PK 已停止"); err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 停止失败", nil)
			return
		}
		state, _ := autopk.LoadState(r.Context(), db, bindingID)
		response.JSON(w, http.StatusOK, 0, "自动 PK 已停止", state)
	}
}

func autoPKStateHandler(db database.Store, scheduler *autopk.Scheduler) http.HandlerFunc {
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
		state, err := autopk.LoadState(r.Context(), db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 状态读取失败", nil)
			return
		}
		if scheduler != nil {
			state.ManualRetry = scheduler.ManualRetryStatus(bindingID)
		}
		response.JSON(w, http.StatusOK, 0, "ok", state)
	}
}

func autoPKRetryHandler(db database.Store, scheduler *autopk.Scheduler) http.HandlerFunc {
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
		if scheduler == nil {
			response.JSON(w, http.StatusServiceUnavailable, 5031, "自动 PK 调度器未启动", nil)
			return
		}
		qq := strings.TrimSpace(r.PathValue("qq"))
		if qq == "" {

			_ = db.QueryRowContext(r.Context(), "SELECT qq_number FROM qq_bindings WHERE id = ?", bindingID).Scan(&qq)
		}
		if qq == "" {
			response.JSON(w, http.StatusBadRequest, 4003, "账号参数不合法", nil)
			return
		}
		status, err := scheduler.Retry(bindingID, qq)
		if errors.Is(err, autopk.ErrManualRetryBusy) {
			response.JSON(w, http.StatusConflict, 4094, "自动 PK 手动重试正在进行中", status)
			return
		}
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 手动重试提交失败", map[string]any{"error": err.Error()})
			return
		}
		response.JSON(w, http.StatusOK, 0, "已提交好友 PK 手动重试", status)
	}
}

func autoPKLogsHandler(db database.Store) http.HandlerFunc {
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
		var logs []autopk.Log
		if r.URL.Query().Get("scope") == "all" {
			before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
			logs, err = autopk.LoadExecutionLogs(r.Context(), db, bindingID, limit, before)
		} else {
			logs, err = autopk.LoadLogs(r.Context(), db, bindingID, limit)
		}
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "自动 PK 日志读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", logs)
	}
}

func manualHirePKHandler(db database.Store, scheduler *autopk.Scheduler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := auth.UserFromContext(r.Context())
		if !ok {
			response.JSON(w, 401, 1001, "请先登录", nil)
			return
		}
		id, err := userBindingID(r, db, user.ID)
		if err != nil {
			writeAutoControlBindingError(w, err)
			return
		}
		if scheduler == nil {
			response.JSON(w, 503, 5031, "自动 PK 调度器未启动", nil)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		progress, err := scheduler.ExecuteHirePK(ctx, id, strings.TrimSpace(r.PathValue("qq")))
		if err != nil {
			response.JSON(w, 409, 4094, err.Error(), progress)
			return
		}
		response.JSON(w, 200, 0, "雇佣 PK 已启动，后续自动结算并继续剩余轮次", progress)
	}
}

