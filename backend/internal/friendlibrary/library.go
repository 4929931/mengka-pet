// Package friendlibrary holds account-scoped interaction rosters.
// Only an authenticated manual refresh may merge a new revision.
// Runtime observations/counters remain in the existing cache/log tables.
package friendlibrary

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/timeutil"
)

var ErrObsolete = errors.New("好友刷新任务已失效，旧好友库保留")

type Entry struct {
	FriendQQ     string `json:"friend_qq"`
	Nickname     string `json:"nickname"`
	HasPet       bool   `json:"has_pet"`
	PetKnown     bool   `json:"pet_known"`
	PetID        string `json:"pet_id"`
	PetCheckedAt string `json:"pet_checked_at"`
	HasSpark     bool   `json:"has_spark"`
}

type Snapshot struct {
	Initialized bool         `json:"initialized"`
	Revision    int64        `json:"revision"`
	RefreshedAt string       `json:"refreshed_at"`
	Friends     []Entry      `json:"friends"`
	Diagnostics *Diagnostics `json:"diagnostics,omitempty"`
}

// Diagnostics describes one manual refresh. Published counts just the entries
// merged in that run, not the resulting roster size or the true QQ friend total.
type Diagnostics struct {
	Received                 int    `json:"received"`
	Unique                   int    `json:"unique"`
	Duplicates               int    `json:"duplicates"`
	ExcludedSelf             int    `json:"excluded_self"`
	ExcludedOfficialPrefix   int    `json:"excluded_official_prefix"`
	Published                int    `json:"published"`
	RelationUnique           int    `json:"relation_unique"`
	RelationOutsideDirectory int    `json:"relation_outside_directory"`
	Completeness             string `json:"completeness"`
}

type Feature int

const (
	Poke Feature = iota + 1
	Touch
	CoinBag
)

func Ready(ctx context.Context, db database.Store, id int64) (bool, error) {
	var revision int64
	err := db.QueryRowContext(ctx, "SELECT revision FROM pet_friend_library_states WHERE qq_binding_id=?", id).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return revision > 0, err
}

// Load uses one read statement so metadata and entries cannot come from
// different published revisions. It never contacts the framework or imports.
func Load(ctx context.Context, db database.Store, id int64) (Snapshot, error) {
	out := Snapshot{Friends: []Entry{}}
	rows, err := db.QueryContext(ctx, `SELECT s.revision,s.refreshed_at,s.diagnostics_json,e.friend_qq,e.nickname,
		e.has_pet,e.pet_known,e.pet_id,e.pet_checked_at,e.has_spark
		FROM pet_friend_library_states s LEFT JOIN pet_friend_library_entries e
		ON e.qq_binding_id=s.qq_binding_id WHERE s.qq_binding_id=? ORDER BY e.friend_qq`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var diagnostics string
		var qq, nickname, petID, checked sql.NullString
		var pet, known, spark sql.NullBool
		if err = rows.Scan(&out.Revision, &out.RefreshedAt, &diagnostics, &qq, &nickname, &pet, &known, &petID, &checked, &spark); err != nil {
			return out, err
		}
		if !out.Initialized && json.Unmarshal([]byte(diagnostics), &out.Diagnostics) != nil {
			return out, errors.New("好友库对账信息损坏，未返回部分名单")
		}
		out.Initialized = true
		if qq.Valid {
			out.Friends = append(out.Friends, Entry{qq.String, nickname.String, pet.Bool, known.Bool, petID.String, checked.String, spark.Bool})
		}
	}
	return out, rows.Err()
}

// Allowed is checked immediately before subsequent actions in long rounds and
// queued claims. A refresh never force-cancels or replays an already-sent action.
func Allowed(ctx context.Context, db database.Store, id int64, qq string, feature Feature) (Entry, bool, error) {
	var item Entry
	err := db.QueryRowContext(ctx, `SELECT friend_qq,nickname,has_pet,pet_known,pet_id,pet_checked_at,has_spark
		FROM pet_friend_library_entries WHERE qq_binding_id=? AND friend_qq=?`, id, qq).
		Scan(&item.FriendQQ, &item.Nickname, &item.HasPet, &item.PetKnown, &item.PetID, &item.PetCheckedAt, &item.HasSpark)
	if errors.Is(err, sql.ErrNoRows) {
		return item, false, nil
	}
	if err != nil {
		return item, false, err
	}
	switch feature {
	case Poke:
		return item, item.PetKnown && item.HasPet, nil
	case Touch:
		return item, item.HasSpark, nil
	case CoinBag:
		return item, item.PetKnown && item.HasPet && item.PetID != "", nil
	default:
		return item, false, errors.New("unknown friend-library feature")
	}
}

func bit(value bool) int {
	if value {
		return 1
	}
	return 0
}

// PublishManual merges only this refresh's entries and leaves unseen rows intact.
// Background tasks cannot publish or seed. The revision and status commit with
// the rows so readers never see a partially merged roster.
func PublishManual(ctx context.Context, db database.Store, id int64, token string, entries []Entry, message string, diagnostics ...Diagnostics) error {
	return publish(ctx, db, id, token, entries, message, false, diagnostics...)
}
func PublishRank(ctx context.Context, db database.Store, id int64, token string, entries []Entry) error {
	n := len(entries)
	return publish(ctx, db, id, token, entries, fmt.Sprintf("等级榜已同步 %d 位宠物好友", n), true, Diagnostics{Received: n, Unique: n, Published: n, Completeness: "unverified"})
}
func publish(ctx context.Context, db database.Store, id int64, token string, entries []Entry, message string, rank bool, diagnostics ...Diagnostics) error {
	if token == "" {
		return ErrObsolete
	}
	var metadata any
	if len(diagnostics) > 1 {
		return errors.New("好友库对账信息重复")
	}
	if len(diagnostics) == 1 {
		d := diagnostics[0]
		if d.Received < 0 || d.Unique < 0 || d.Duplicates < 0 || d.ExcludedSelf < 0 ||
			d.ExcludedOfficialPrefix < 0 || d.RelationUnique < 0 || d.RelationOutsideDirectory < 0 ||
			d.Completeness != "unverified" || d.Published != len(entries) ||
			d.Received != d.Unique+d.Duplicates ||
			d.Unique != d.Published+d.ExcludedSelf+d.ExcludedOfficialPrefix ||
			d.RelationOutsideDirectory > d.RelationUnique {
			return errors.New("好友库对账数量不一致，旧版本保留")
		}
		metadata = d
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(entries))
	for _, item := range entries {
		qq, err := strconv.ParseInt(item.FriendQQ, 10, 64)
		if err != nil || qq < 1 || strings.TrimSpace(item.FriendQQ) != item.FriendQQ || seen[item.FriendQQ] {
			return fmt.Errorf("好友库包含无效或重复账号，旧版本保留")
		}
		if item.PetID != "" && (!item.PetKnown || !item.HasPet) {
			return errors.New("好友宠物快照不一致，旧版本保留")
		}
		seen[item.FriendQQ] = true
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timeutil.Now()
	result, err := tx.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET updated_at=?
		WHERE qq_binding_id=? AND job_token=? AND status='running'`, now, id, token)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrObsolete
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO pet_friend_library_states(qq_binding_id,revision,refreshed_at,diagnostics_json) VALUES(?,1,?,?)
		ON CONFLICT(qq_binding_id) DO UPDATE SET revision=revision+1,refreshed_at=excluded.refreshed_at,
		diagnostics_json=excluded.diagnostics_json`, id, now, string(encoded)); err != nil {
		return err
	}
	for _, item := range entries {
		if rank {
			if item.PetID == "" {
				return errors.New("等级榜缺少宠物 ID")
			}
			item.PetCheckedAt = now
			if _, err = tx.ExecContext(ctx, `INSERT INTO qq_friends(qq_binding_id,friend_qq,has_pet,pet_id,pet_checked_at,updated_at)
            VALUES(?,?,1,?,?,?) ON CONFLICT(qq_binding_id,friend_qq) DO UPDATE SET
            has_pet=1,pet_data=CASE WHEN pet_id=excluded.pet_id THEN pet_data ELSE NULL END,
            pet_id=excluded.pet_id,pet_checked_at=excluded.pet_checked_at,updated_at=excluded.updated_at,missing_count=0,missing_since=''`, id, item.FriendQQ, item.PetID, now, now); err != nil {
				return err
			}
			if err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(q.nickname,''),e.nickname,'')
            FROM qq_friends q LEFT JOIN pet_friend_library_entries e USING(qq_binding_id,friend_qq)
            WHERE q.qq_binding_id=? AND q.friend_qq=?`, id, item.FriendQQ).Scan(&item.Nickname); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO pet_friend_library_entries
			(qq_binding_id,friend_qq,nickname,has_pet,pet_known,pet_id,pet_checked_at,has_spark) VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(qq_binding_id,friend_qq) DO UPDATE SET nickname=excluded.nickname,
			has_pet=excluded.has_pet,pet_known=excluded.pet_known,pet_id=excluded.pet_id,
			pet_checked_at=excluded.pet_checked_at,has_spark=excluded.has_spark`,
			id, item.FriendQQ, item.Nickname, bit(item.HasPet), bit(item.PetKnown), item.PetID, item.PetCheckedAt, bit(item.HasSpark)); err != nil {
			return err
		}
	}
	if rank {
		n := len(entries)
		if _, err = tx.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET total_count=?,received_count=?,saved_count=?,stored_count=(SELECT COUNT(*) FROM qq_friends WHERE qq_binding_id=?) WHERE qq_binding_id=? AND job_token=?`, n, n, n, id, id, token); err != nil {
			return err
		}
	}
	result, err = tx.ExecContext(ctx, `UPDATE qq_friend_refresh_states SET status='completed',message=?,error='',
		finished_at=?,updated_at=? WHERE qq_binding_id=? AND job_token=? AND status='running'`, message, now, now, id, token)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrObsolete
	}
	return tx.Commit()
}
