package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/response"
)

type appearanceSettings struct {
	Accent       string `json:"accent"`
	Radius       int    `json:"radius"`
	FontSize     int    `json:"font_size"`
	ContentWidth int    `json:"content_width"`
	Compact      bool   `json:"compact"`
	DarkSidebar  bool   `json:"dark_sidebar"`
}

var appearanceColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// 校验保存的外观配置。逐个消费字段可区分缺省、null 和合法的 0 或 false，也拒绝重复键。
func decodeAppearance(r io.Reader) (appearanceSettings, bool) {
	var cfg appearanceSettings
	fields := map[string]any{
		"accent": &cfg.Accent, "radius": &cfg.Radius, "font_size": &cfg.FontSize,
		"content_width": &cfg.ContentWidth, "compact": &cfg.Compact, "dark_sidebar": &cfg.DarkSidebar,
	}
	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return cfg, false
	}
	for dec.More() {
		token, err := dec.Token()
		key, _ := token.(string)
		dest, ok := fields[key]
		if err != nil || !ok {
			return cfg, false
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil || string(raw) == "null" || json.Unmarshal(raw, dest) != nil {
			return cfg, false
		}
		delete(fields, key)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || len(fields) != 0 || dec.Decode(new(any)) != io.EOF {
		return cfg, false
	}
	return cfg, appearanceColor.MatchString(cfg.Accent) &&
		cfg.Radius >= 0 && cfg.Radius <= 24 &&
		cfg.FontSize >= 13 && cfg.FontSize <= 18 &&
		cfg.ContentWidth >= 1120 && cfg.ContentWidth <= 1920
}

func appearanceHandler(db database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var raw string
		err := db.QueryRowContext(r.Context(), "SELECT setting_value FROM system_settings WHERE setting_key = 'appearance'").Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			response.JSON(w, http.StatusInternalServerError, 9002, "外观设置读取失败", nil)
			return
		}
		cfg, ok := decodeAppearance(strings.NewReader(raw))
		if !ok {
			cfg = appearanceSettings{Accent: "#3678ed", Radius: 10, FontSize: 15, ContentWidth: 1440}
		}
		response.JSON(w, http.StatusOK, 0, "ok", cfg)
	}
}
