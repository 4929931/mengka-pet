package server

import (
	"encoding/json"
	"io"
	"net/http"

	"qq-pet/backend/internal/auth"
	"qq-pet/backend/internal/autocontrol"
	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/response"
)

func autoControlRhythmHandler(db database.Store, scheduler *autocontrol.Scheduler) http.HandlerFunc {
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
		rhythm, err := autocontrol.LoadRhythm(ctx, db, bindingID)
		if err != nil {
			response.JSON(w, http.StatusInternalServerError, 9002, "作息设置读取失败", nil)
			return
		}
		if r.Method == http.MethodPut {
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			decoder.DisallowUnknownFields()
			var input *autocontrol.Rhythm
			if decoder.Decode(&input) != nil || input == nil || decoder.Decode(new(any)) != io.EOF {
				response.JSON(w, http.StatusBadRequest, 4003, "作息设置格式无效", nil)
				return
			}
			if err := input.Validate(); err != nil {
				response.JSON(w, http.StatusBadRequest, 4003, err.Error(), nil)
				return
			}
			if err := autocontrol.SaveRhythm(ctx, db, bindingID, *input); err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "作息设置保存失败", nil)
				return
			}
			rhythm, err = autocontrol.LoadRhythm(ctx, db, bindingID)
			if err != nil {
				response.JSON(w, http.StatusInternalServerError, 9002, "作息设置回读失败", nil)
				return
			}
			if scheduler != nil {
				scheduler.NotifyRhythmChanged(bindingID)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		response.JSON(w, http.StatusOK, 0, "ok", rhythm)
	}
}
