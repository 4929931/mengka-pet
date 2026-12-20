package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/response"
)

func autoControlWelfareHandler(db database.Store, scheduler *autocontrol.Scheduler) http.HandlerFunc {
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
		ctx := r.Context()
		if r.Method == http.MethodPatch {
			var input struct {
				Key     string  `json:"key"`
				RunTime *string `json:"run_time"`
				Enabled *bool   `json:"enabled"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&input) != nil || (input.Enabled == nil) == (input.RunTime == nil) || decoder.Decode(new(any)) != io.EOF {
				response.JSON(w, http.StatusBadRequest, 4003, "请指定福利项目和开关状态", nil)
				return
			}
			if input.RunTime != nil {
				if input.Key != "" || !autocontrol.ValidWelfareTime(*input.RunTime) {
					response.JSON(w, 400, 4003, "请使用 HH:MM 格式", nil)
					return
				}
				if autocontrol.SaveWelfareTime(ctx, db, bindingID, *input.RunTime) != nil {
					response.JSON(w, 500, 9002, "时间保存失败", nil)
					return
				}
			} else if err := autocontrol.SaveWelfareSwitch(ctx, db, bindingID, input.Key, *input.Enabled); err != nil {
				if errors.Is(err, autocontrol.ErrUnknownSwitch) || errors.Is(err, autocontrol.ErrWelfareUnavailable) {
					response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
				} else {
					response.JSON(w, http.StatusInternalServerError, 9002, "福利开关保存失败", nil)
				}
				return
			}
		}
		cfg, err := autocontrol.LoadConfig(ctx, db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "福利配置读取失败", nil)
			return
		}
		if r.Method == http.MethodPatch && scheduler != nil {
			if cfg.Enabled || autocontrol.HasAnyIndependentFeature(cfg) {
				scheduler.StartBinding(context.Background(), bindingID, strings.TrimSpace(r.PathValue("qq")))
				scheduler.NotifyWelfare(bindingID)
			} else {
				scheduler.StopBinding(bindingID)
			}
		}
		state, err := autocontrol.LoadWelfare(ctx, db, bindingID, cfg)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "福利状态读取失败", nil)
			return
		}
		response.JSON(w, http.StatusOK, 0, "ok", state)
	}
}
