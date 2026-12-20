package database

import (
	"strconv"
	"strings"
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// LiteralContainsPattern must be used with SQLite LIKE ? ESCAPE '\'.
func LiteralContainsPattern(keyword string) string {
	return "%" + likeEscaper.Replace(keyword) + "%"
}

// SearchRecordID also accepts the "#123" form shown in mobile list entries.
func SearchRecordID(keyword string) (int64, bool) {
	text := strings.TrimPrefix(keyword, "#")
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return id, err == nil && id > 0
}
