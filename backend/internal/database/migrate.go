package database

import (
	"strings"
)

const schema = `
CREATE TABLE IF NOT EXISTS pet_manual_pk_states (
    qq_binding_id INTEGER PRIMARY KEY,
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0,1)),
    target_starts INTEGER NOT NULL DEFAULT 10,
    today_starts INTEGER NOT NULL DEFAULT 0,
    total_starts INTEGER NOT NULL DEFAULT 0,
    today_date TEXT NOT NULL DEFAULT '',
    rounds INTEGER NOT NULL DEFAULT 0,
    cursor TEXT NOT NULL DEFAULT '',
    story_id TEXT NOT NULL DEFAULT '',
    current_user_id TEXT NOT NULL DEFAULT '',
    current_pet_id TEXT NOT NULL DEFAULT '',
    current_attempt INTEGER NOT NULL DEFAULT 0,
    message TEXT NOT NULL DEFAULT '手动 PK 未启动',
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS pet_manual_pk_daily_opponents (
    qq_binding_id INTEGER NOT NULL,
    opponent_user_id TEXT NOT NULL,
    run_date TEXT NOT NULL,
    start_count INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (qq_binding_id, opponent_user_id, run_date),
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS pet_manual_pk_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_pet_manual_pk_logs_binding ON pet_manual_pk_logs(qq_binding_id,id DESC);

CREATE TABLE IF NOT EXISTS pet_friend_library_states (
    qq_binding_id INTEGER PRIMARY KEY REFERENCES qq_bindings(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL CHECK (revision > 0),
    refreshed_at TEXT NOT NULL,
    diagnostics_json TEXT NOT NULL DEFAULT 'null'
);
CREATE TABLE IF NOT EXISTS pet_friend_library_entries (
    qq_binding_id INTEGER NOT NULL REFERENCES pet_friend_library_states(qq_binding_id) ON DELETE CASCADE,
    friend_qq TEXT NOT NULL,
    nickname TEXT NOT NULL DEFAULT '',
    has_pet INTEGER NOT NULL CHECK (has_pet IN (0,1)),
    pet_known INTEGER NOT NULL CHECK (pet_known IN (0,1)),
    pet_id TEXT NOT NULL DEFAULT '',
    pet_checked_at TEXT NOT NULL DEFAULT '',
    has_spark INTEGER NOT NULL CHECK (has_spark IN (0,1)),
    PRIMARY KEY (qq_binding_id,friend_qq)
);
CREATE INDEX IF NOT EXISTS idx_friend_library_pet ON pet_friend_library_entries(qq_binding_id,has_pet,friend_qq);
CREATE INDEX IF NOT EXISTS idx_friend_library_spark ON pet_friend_library_entries(qq_binding_id,has_spark,friend_qq);
CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'user',
    status TEXT NOT NULL DEFAULT 'active',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS wallets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL UNIQUE,
    coins INTEGER NOT NULL DEFAULT 0 CHECK (coins >= 0),
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS wallet_transactions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    wallet_id INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    amount INTEGER NOT NULL,
    balance_after INTEGER NOT NULL CHECK (balance_after >= 0),
    transaction_type TEXT NOT NULL,
    reference_id TEXT,
    description TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (wallet_id) REFERENCES wallets(id) ON DELETE CASCADE,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS system_settings (
    setting_key TEXT PRIMARY KEY,
    setting_value TEXT NOT NULL,
    updated_by INTEGER,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS admin_audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    admin_user_id INTEGER NOT NULL,
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id TEXT,
    details TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (admin_user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_settings_updated_by ON system_settings(updated_by);
CREATE INDEX IF NOT EXISTS idx_audit_admin_user_id ON admin_audit_logs(admin_user_id);
CREATE INDEX IF NOT EXISTS idx_audit_resource ON admin_audit_logs(resource_type, resource_id);

CREATE TABLE IF NOT EXISTS redeem_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code_hash TEXT NOT NULL UNIQUE,
    code_ciphertext TEXT,
    amount INTEGER NOT NULL CHECK (amount > 0),
    status TEXT NOT NULL DEFAULT 'unused' CHECK (status IN ('unused', 'redeemed')),
    created_by INTEGER NOT NULL,
    redeemed_by INTEGER,
    redeemed_at TEXT,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (redeemed_by) REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_redeem_codes_status ON redeem_codes(status);
CREATE INDEX IF NOT EXISTS idx_redeem_codes_created_by ON redeem_codes(created_by);

CREATE TABLE IF NOT EXISTS announcements (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
    created_by INTEGER NOT NULL,
    updated_by INTEGER,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE CASCADE,
    FOREIGN KEY (updated_by) REFERENCES users(id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS idx_announcements_status ON announcements(status, id);

CREATE TABLE IF NOT EXISTS mokant_nodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    host TEXT NOT NULL,
    port INTEGER NOT NULL CHECK (port >= 1 AND port <= 65535),
    token TEXT NOT NULL DEFAULT '',
    is_default INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_mokant_nodes_default ON mokant_nodes(is_default) WHERE is_default = 1;

CREATE TABLE IF NOT EXISTS qq_bindings (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_number TEXT NOT NULL UNIQUE,
    user_id INTEGER,
    node_id INTEGER NOT NULL DEFAULT 1,
	login_node_id INTEGER NOT NULL DEFAULT 0,
	login_node_name TEXT NOT NULL DEFAULT '',
    service_months INTEGER NOT NULL DEFAULT 1,
    service_expires_at TEXT,
    password_encrypted TEXT NOT NULL DEFAULT '',
    device_profile_id INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL,
    FOREIGN KEY (node_id) REFERENCES mokant_nodes(id) ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS qq_plans (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    price INTEGER NOT NULL CHECK (price >= 0),
    service_days INTEGER NOT NULL CHECK (service_days > 0),
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_qq_plans_status_sort ON qq_plans(status, sort_order, id);

CREATE INDEX IF NOT EXISTS idx_qq_bindings_user_id ON qq_bindings(user_id);

CREATE TABLE IF NOT EXISTS qq_friends (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL,
    friend_qq TEXT NOT NULL,
    nickname TEXT NOT NULL DEFAULT '',
    has_pet INTEGER NOT NULL DEFAULT 0 CHECK (has_pet IN (0, 1)),
    friend_data TEXT NOT NULL DEFAULT '{}',
    pet_id TEXT NOT NULL DEFAULT '',
    pet_data TEXT,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (qq_binding_id, friend_qq),
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_qq_friends_binding ON qq_friends(qq_binding_id, id);
CREATE INDEX IF NOT EXISTS idx_qq_friends_auto_poke ON qq_friends(qq_binding_id, has_pet, updated_at, friend_qq);

CREATE TABLE IF NOT EXISTS pet_friend_checks (
    qq_binding_id INTEGER NOT NULL,
    friend_qq TEXT NOT NULL,
    kind TEXT NOT NULL,
    checked_at INTEGER NOT NULL DEFAULT 0,
    retry_after INTEGER NOT NULL DEFAULT 0,
    failures INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (qq_binding_id, friend_qq, kind),
    FOREIGN KEY (qq_binding_id, friend_qq) REFERENCES qq_friends(qq_binding_id, friend_qq) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_pet_friend_checks_due ON pet_friend_checks(qq_binding_id, kind, retry_after, checked_at);

CREATE TABLE IF NOT EXISTS pet_native_friend_care_checks (
    qq_binding_id INTEGER NOT NULL REFERENCES qq_bindings(id) ON DELETE CASCADE,
    friend_qq TEXT NOT NULL,
    checked_at INTEGER NOT NULL DEFAULT 0,
    retry_after INTEGER NOT NULL DEFAULT 0,
    failures INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (qq_binding_id, friend_qq)
);

CREATE TABLE IF NOT EXISTS qq_friend_refresh_states (
    qq_binding_id INTEGER PRIMARY KEY,
    status TEXT NOT NULL DEFAULT 'idle',
    message TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    started_at TEXT,
    finished_at TEXT,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    total_count INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_profiles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL UNIQUE,
    pet_id TEXT NOT NULL,
    pet_name TEXT NOT NULL DEFAULT '',
    story_id TEXT NOT NULL DEFAULT '',
    baseline_attributes TEXT,
    baseline_gold INTEGER,
    pk_power INTEGER,
    baseline_pk_power INTEGER,
    dominant_type INTEGER,
    pk_updated_at TEXT,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_pet_profiles_pet_id ON pet_profiles(pet_id);


CREATE TABLE IF NOT EXISTS pet_daily_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL,
    snapshot_date TEXT NOT NULL,
    attributes TEXT NOT NULL DEFAULT '{}',
    gold INTEGER,
    pk_power INTEGER,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (qq_binding_id, snapshot_date),
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_pet_daily_snapshots_binding_date ON pet_daily_snapshots(qq_binding_id, snapshot_date DESC);

CREATE TABLE IF NOT EXISTS pet_auto_pk_configs (
    qq_binding_id INTEGER PRIMARY KEY,
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    target_starts INTEGER NOT NULL DEFAULT 10 CHECK (target_starts >= 0),
    start_time TEXT NOT NULL DEFAULT '06:00',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_auto_pk_internal_pets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    pet_id TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_pet_auto_pk_internal_pets_id ON pet_auto_pk_internal_pets(id);

CREATE TABLE IF NOT EXISTS pet_auto_pk_states (
    qq_binding_id INTEGER PRIMARY KEY,
    running INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1)),
    successful_starts INTEGER NOT NULL DEFAULT 0 CHECK (successful_starts >= 0),
    last_opponent_user_id TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '未启动自动 PK',
    last_error TEXT NOT NULL DEFAULT '',
    last_run_at TEXT,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_auto_pk_daily_opponents (
    qq_binding_id INTEGER NOT NULL,
    opponent_user_id TEXT NOT NULL,
    run_date TEXT NOT NULL,
    start_count INTEGER NOT NULL DEFAULT 0 CHECK (start_count >= 0),
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (qq_binding_id, opponent_user_id, run_date),
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_pet_auto_pk_daily_binding_date ON pet_auto_pk_daily_opponents(qq_binding_id, run_date);

CREATE TABLE IF NOT EXISTS pet_auto_pk_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL,
    action TEXT NOT NULL,
    opponent_user_id TEXT NOT NULL DEFAULT '0',
    opponent_pet_id TEXT NOT NULL DEFAULT '',
    opponent_power INTEGER NOT NULL DEFAULT 0,
    success INTEGER NOT NULL DEFAULT 0 CHECK (success IN (0, 1)),
    message TEXT NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_pet_auto_pk_logs_binding_created ON pet_auto_pk_logs(qq_binding_id, id DESC);

CREATE TABLE IF NOT EXISTS pet_auto_control_configs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL UNIQUE,
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    learning_target TEXT NOT NULL DEFAULT '力量',
    activity_order TEXT NOT NULL DEFAULT '["school","work","adventure"]',
    plan_json TEXT NOT NULL DEFAULT '[]',
    school_count INTEGER NOT NULL DEFAULT 0 CHECK (school_count >= 0),
    work_count INTEGER NOT NULL DEFAULT 0 CHECK (work_count >= 0),
    adventure_count INTEGER NOT NULL DEFAULT 0 CHECK (adventure_count >= 0),
    school_remaining INTEGER NOT NULL DEFAULT 0 CHECK (school_remaining >= 0),
    work_remaining INTEGER NOT NULL DEFAULT 0 CHECK (work_remaining >= 0),
    adventure_remaining INTEGER NOT NULL DEFAULT 0 CHECK (adventure_remaining >= 0),
    school_executed INTEGER NOT NULL DEFAULT 0 CHECK (school_executed >= 0),
    work_executed INTEGER NOT NULL DEFAULT 0 CHECK (work_executed >= 0),
    adventure_executed INTEGER NOT NULL DEFAULT 0 CHECK (adventure_executed >= 0),
    school_control_mode TEXT NOT NULL DEFAULT 'count' CHECK (school_control_mode IN ('count', 'duration')),
    work_control_mode TEXT NOT NULL DEFAULT 'count' CHECK (work_control_mode IN ('count', 'duration')),
    adventure_control_mode TEXT NOT NULL DEFAULT 'count' CHECK (adventure_control_mode IN ('count', 'duration')),
    school_duration_seconds INTEGER NOT NULL DEFAULT 0 CHECK (school_duration_seconds >= 0),
    work_duration_seconds INTEGER NOT NULL DEFAULT 0 CHECK (work_duration_seconds >= 0),
    adventure_duration_seconds INTEGER NOT NULL DEFAULT 0 CHECK (adventure_duration_seconds >= 0),
    school_duration_executed INTEGER NOT NULL DEFAULT 0 CHECK (school_duration_executed >= 0),
    work_duration_executed INTEGER NOT NULL DEFAULT 0 CHECK (work_duration_executed >= 0),
    adventure_duration_executed INTEGER NOT NULL DEFAULT 0 CHECK (adventure_duration_executed >= 0),
    work_option TEXT NOT NULL DEFAULT '',
    auto_feed_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_feed_enabled IN (0, 1)),
    auto_feed_threshold INTEGER NOT NULL DEFAULT 30 CHECK (auto_feed_threshold >= 0),
    auto_feed_food TEXT NOT NULL DEFAULT '饼干',
    auto_bathe_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_bathe_enabled IN (0, 1)),
    auto_bathe_threshold INTEGER NOT NULL DEFAULT 30 CHECK (auto_bathe_threshold >= 0),
    auto_bathe_item TEXT NOT NULL DEFAULT '香皂片',
    encourage_probability INTEGER NOT NULL DEFAULT 100 CHECK (encourage_probability BETWEEN 0 AND 100),
    auto_poke_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_poke_enabled IN (0, 1)),
    auto_poke_daily_limit INTEGER NOT NULL DEFAULT 0 CHECK (auto_poke_daily_limit >= 0),
    auto_poke_daily_count INTEGER NOT NULL DEFAULT 0 CHECK (auto_poke_daily_count >= 0),
    auto_poke_interval_seconds INTEGER NOT NULL DEFAULT 1 CHECK (auto_poke_interval_seconds >= 1),
    auto_poke_last_run_at TEXT,
    auto_poke_last_friend_qq TEXT NOT NULL DEFAULT '',
    auto_feed_friend_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_feed_friend_enabled IN (0, 1)),
    auto_feed_friend_daily_limit INTEGER NOT NULL DEFAULT 0 CHECK (auto_feed_friend_daily_limit >= 0),
    auto_feed_friend_daily_count INTEGER NOT NULL DEFAULT 0 CHECK (auto_feed_friend_daily_count >= 0),
    auto_feed_friend_interval_seconds INTEGER NOT NULL DEFAULT 60 CHECK (auto_feed_friend_interval_seconds >= 1),
    auto_feed_friend_last_run_at TEXT,
    auto_feed_friend_last_friend_qq TEXT NOT NULL DEFAULT '',
    auto_feed_friend_food_id TEXT NOT NULL DEFAULT '',
    auto_feed_friend_type INTEGER NOT NULL DEFAULT 0,
    auto_feed_friend_threshold INTEGER NOT NULL DEFAULT 30 CHECK (auto_feed_friend_threshold >= 0),
    auto_hire_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_hire_enabled IN (0, 1)),
    auto_hire_whitelist TEXT NOT NULL DEFAULT '[]',
    auto_poke_friend_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_poke_friend_enabled IN (0, 1)),
    auto_feed_friend_whitelist TEXT NOT NULL DEFAULT '[]',
    last_reset_date TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_auto_control_rhythm (
    qq_binding_id INTEGER PRIMARY KEY REFERENCES qq_bindings(id) ON DELETE CASCADE,
    quiet_enabled INTEGER NOT NULL,
    quiet_start TEXT NOT NULL,
    quiet_end TEXT NOT NULL,
    task_interval_seconds INTEGER NOT NULL,
    settlement_wait_seconds INTEGER NOT NULL,
    detection_interval_seconds INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS pet_welfare_schedule (
    qq_binding_id INTEGER PRIMARY KEY REFERENCES qq_bindings(id) ON DELETE CASCADE,
    run_time TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pet_daily_welfare (
    qq_binding_id INTEGER NOT NULL REFERENCES qq_bindings(id) ON DELETE CASCADE,
    task TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
    run_date TEXT NOT NULL DEFAULT '',
    last_run_at TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (qq_binding_id, task)
);

INSERT INTO pet_daily_welfare(qq_binding_id,task,enabled)
SELECT qq_binding_id,'christmas',MAX(enabled) FROM pet_daily_welfare
WHERE task IN ('christmas_checkin','christmas_share') GROUP BY qq_binding_id
ON CONFLICT(qq_binding_id,task) DO NOTHING;
DELETE FROM pet_daily_welfare WHERE task IN ('christmas_checkin','christmas_share');

CREATE TABLE IF NOT EXISTS pet_protocol_receipts (
    qq_binding_id INTEGER NOT NULL REFERENCES qq_bindings(id) ON DELETE CASCADE,
    task TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'running',
    created_at TEXT NOT NULL,
    PRIMARY KEY (qq_binding_id, task, resource_id)
);

CREATE TABLE IF NOT EXISTS pet_auto_control_states (
    qq_binding_id INTEGER PRIMARY KEY,
    running INTEGER NOT NULL DEFAULT 0 CHECK (running IN (0, 1)),
    current_activity TEXT NOT NULL DEFAULT '',
    current_option TEXT NOT NULL DEFAULT '',
    current_story_id TEXT NOT NULL DEFAULT '',
    current_plan_item_id TEXT NOT NULL DEFAULT '',
    current_duration_seconds INTEGER NOT NULL DEFAULT 0,
    next_activity_start_ns INTEGER NOT NULL DEFAULT 0,
    settlement_ready_story_id TEXT NOT NULL DEFAULT '',
    settlement_ready_ns INTEGER NOT NULL DEFAULT 0,
    message TEXT NOT NULL DEFAULT '未启动自动控制',
    last_action TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    last_run_at TEXT,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_auto_control_completions (
    qq_binding_id INTEGER NOT NULL,
    story_id TEXT NOT NULL,
    activity TEXT NOT NULL,
    duration_seconds INTEGER NOT NULL DEFAULT 0,
    completed_at TEXT NOT NULL,
    PRIMARY KEY (qq_binding_id, story_id),
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_work_completions_date ON pet_auto_control_completions(qq_binding_id,activity,completed_at);
CREATE TABLE IF NOT EXISTS pet_work_ad_claims (
    qq_binding_id INTEGER NOT NULL,
    story_id TEXT NOT NULL,
    last_run_at TEXT NOT NULL,
    status TEXT NOT NULL,
    message TEXT NOT NULL,
    PRIMARY KEY (qq_binding_id, story_id),
    FOREIGN KEY (qq_binding_id,story_id) REFERENCES pet_auto_control_completions(qq_binding_id,story_id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS pet_auto_control_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    qq_binding_id INTEGER NOT NULL,
    action TEXT NOT NULL,
    activity TEXT NOT NULL DEFAULT '',
    option_name TEXT NOT NULL DEFAULT '',
    success INTEGER NOT NULL DEFAULT 0 CHECK (success IN (0, 1)),
    message TEXT NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (qq_binding_id) REFERENCES qq_bindings(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_pet_auto_control_logs_binding_created ON pet_auto_control_logs(qq_binding_id, id DESC);
-- 喂食好友候选 SQL 的两个相关子查询按 (binding, action, option, success, created_at) 过滤，
-- 缺该复合索引时会对每个 binding 扫描海量日志行，导致 CPU 打满、页面 502。
CREATE INDEX IF NOT EXISTS idx_pacl_feed_lookup ON pet_auto_control_logs(qq_binding_id, action, option_name, success, created_at);

INSERT OR IGNORE INTO system_settings (setting_key, setting_value) VALUES ('registration_enabled', 'true');
INSERT OR IGNORE INTO system_settings (setting_key, setting_value) VALUES ('register_gift_coins', '0');
INSERT OR IGNORE INTO system_settings (setting_key, setting_value) VALUES ('system_name', '萌卡宠物');
INSERT OR IGNORE INTO mokant_nodes (id, name, host, port, token, is_default)
VALUES (1, '默认节点',
    COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_host'), '127.0.0.1'),
    CAST(COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_port'), '3001') AS INTEGER),
    COALESCE((SELECT setting_value FROM system_settings WHERE setting_key = 'mokant_token'), ''), 1);
INSERT OR IGNORE INTO qq_plans (id, name, price, service_days, description, status, sort_order) VALUES (1, '按月套餐', 0, 30, '按 30 天购买账号服务', 'active', 0);
INSERT OR IGNORE INTO wallets (user_id, coins) SELECT id, 0 FROM users;

CREATE TABLE IF NOT EXISTS pet_hire_pk_progress (
 qq_binding_id INTEGER PRIMARY KEY REFERENCES qq_bindings(id) ON DELETE CASCADE,
 day TEXT NOT NULL, completed INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0,
 phase TEXT NOT NULL DEFAULT 'idle', friend_qq TEXT NOT NULL DEFAULT '', own_pet TEXT NOT NULL DEFAULT '',
 guard_pet TEXT NOT NULL DEFAULT '', opponent_qq TEXT NOT NULL DEFAULT '', opponent_pet TEXT NOT NULL DEFAULT '',
 story_id TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS pet_hire_pk_friend_progress (
 qq_binding_id INTEGER NOT NULL REFERENCES qq_bindings(id) ON DELETE CASCADE,
 day TEXT NOT NULL, completed INTEGER NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0,
 phase TEXT NOT NULL DEFAULT 'idle', friend_qq TEXT NOT NULL, own_pet TEXT NOT NULL DEFAULT '',
 guard_pet TEXT NOT NULL DEFAULT '', opponent_qq TEXT NOT NULL DEFAULT '', opponent_pet TEXT NOT NULL DEFAULT '',
 story_id TEXT NOT NULL DEFAULT '', message TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL,
 PRIMARY KEY(qq_binding_id,day,friend_qq)
);
CREATE TABLE IF NOT EXISTS pet_hire_pk_target_policy (
 qq_binding_id INTEGER NOT NULL REFERENCES qq_bindings(id) ON DELETE CASCADE,
 day TEXT NOT NULL, targets_json TEXT NOT NULL DEFAULT '{}', failures INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(qq_binding_id,day)
);
`

func Migrate(db Store) error {
	// Schema checks and all DDL/DML must use the same writable pool. Do not
	// route migration SELECTs through the read-only service query methods.
	db = Writer(db)
	_, err := db.Exec(schema)
	if err != nil {
		return err
	}
	for _, statement := range []string{
		"ALTER TABLE pet_friend_library_states ADD COLUMN diagnostics_json TEXT NOT NULL DEFAULT 'null'",
		"ALTER TABLE qq_friends ADD COLUMN pet_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE qq_friend_refresh_states ADD COLUMN total_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_bindings ADD COLUMN service_months INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE qq_bindings ADD COLUMN service_expires_at TEXT",
		"ALTER TABLE qq_bindings ADD COLUMN node_id INTEGER",
		"UPDATE qq_bindings SET node_id = 1 WHERE node_id IS NULL",
		"CREATE INDEX IF NOT EXISTS idx_qq_bindings_node_id ON qq_bindings(node_id)",
		"ALTER TABLE qq_bindings ADD COLUMN login_node_id INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_bindings ADD COLUMN login_node_name TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS idx_qq_bindings_login_node_id ON qq_bindings(login_node_id)",
		"ALTER TABLE pet_profiles ADD COLUMN story_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_profiles ADD COLUMN baseline_attributes TEXT",
		"ALTER TABLE pet_profiles ADD COLUMN baseline_gold INTEGER",
		"ALTER TABLE pet_profiles ADD COLUMN pk_power INTEGER",
		"ALTER TABLE pet_profiles ADD COLUMN baseline_pk_power INTEGER",
		"ALTER TABLE pet_profiles ADD COLUMN dominant_type INTEGER",
		"ALTER TABLE pet_profiles ADD COLUMN pk_updated_at TEXT",
		"ALTER TABLE pet_auto_pk_logs ADD COLUMN opponent_power INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN start_time TEXT NOT NULL DEFAULT '00:00'",
		// Defaults apply to new rows; never overwrite existing task preferences at startup.
		"ALTER TABLE redeem_codes ADD COLUMN code_ciphertext TEXT",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN care_cooldown_seconds INTEGER NOT NULL DEFAULT 60",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_threshold INTEGER NOT NULL DEFAULT 30",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_food TEXT NOT NULL DEFAULT '饼干'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_threshold INTEGER NOT NULL DEFAULT 30",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_item TEXT NOT NULL DEFAULT '香皂片'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN encourage_probability INTEGER NOT NULL DEFAULT 100",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_daily_limit INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_daily_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_interval_seconds INTEGER NOT NULL DEFAULT 60",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_last_run_at TEXT",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_last_friend_qq TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_food_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_type INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_threshold INTEGER NOT NULL DEFAULT 30",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_start_time TEXT NOT NULL DEFAULT '00:00'",
		// Preserve the user's configured poke start time across a rollback/restart.
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_daily_limit INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_daily_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_interval_seconds INTEGER NOT NULL DEFAULT 1",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_last_run_at TEXT",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_last_friend_qq TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN last_reset_date TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN school_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN work_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN adventure_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN school_control_mode TEXT NOT NULL DEFAULT 'count'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN work_control_mode TEXT NOT NULL DEFAULT 'count'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN adventure_control_mode TEXT NOT NULL DEFAULT 'count'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN school_duration_seconds INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN work_duration_seconds INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN adventure_duration_seconds INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN school_duration_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN work_duration_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN adventure_duration_executed INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN work_option TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN plan_json TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE pet_auto_control_states ADD COLUMN current_story_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_states ADD COLUMN current_plan_item_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_states ADD COLUMN current_duration_seconds INTEGER NOT NULL DEFAULT 0",
		// Activity start is immutable; last_run_at is a mutable diagnostic heartbeat.
		"ALTER TABLE pet_auto_control_states ADD COLUMN activity_started_at TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_states ADD COLUMN settlement_pending INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_states ADD COLUMN next_activity_start_ns INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_states ADD COLUMN settlement_ready_story_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_states ADD COLUMN settlement_ready_ns INTEGER NOT NULL DEFAULT 0",
		"UPDATE pet_auto_control_configs SET school_executed = MAX(school_count - school_remaining, 0), work_executed = MAX(work_count - work_remaining, 0), adventure_executed = MAX(adventure_count - adventure_remaining, 0) WHERE school_executed = 0 AND work_executed = 0 AND adventure_executed = 0",
		"DELETE FROM system_settings WHERE setting_key = 'qq_monthly_price'",
		// 自动打工雇佣好友 / 提醒好友关心宠物 / 喂食好友指定名单
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_hire_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_poke_friend_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_feed_friend_whitelist TEXT NOT NULL DEFAULT '[]'",
		// 账号密码与设备指纹（加密存储），用于框架账号库丢失时自动重新注册
		"ALTER TABLE qq_bindings ADD COLUMN password_encrypted TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE qq_bindings ADD COLUMN device_profile_id INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_bindings ADD COLUMN protocol_id INTEGER NOT NULL DEFAULT 1",
		// 金币福袋：自动领取自己福袋 / 好友福袋
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_self_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_friend_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_friend_interval_seconds INTEGER NOT NULL DEFAULT 60",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_friend_last_run_at TEXT",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_friend_whitelist TEXT NOT NULL DEFAULT '[]'",
		// 好友福袋滚动复查间隔（秒），默认 3 小时；同一好友每隔该时长复查一次。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_friend_recheck_seconds INTEGER NOT NULL DEFAULT 10800",
		// 好友福袋当天已检查标记（不产生日志，避免对无福袋好友重复查询刷屏）
		"ALTER TABLE qq_friends ADD COLUMN coin_bag_checked_date TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS idx_qq_friends_coin_bag ON qq_friends(qq_binding_id, has_pet, coin_bag_checked_date)",
		// 好友福袋滚动复查：最近一次检查时间戳（RFC3339）。替代“当天只查一次”，
		// 改为按时间间隔复查，避免白天查无福袋、傍晚才产生的好友福袋当天漏领。
		"ALTER TABLE qq_friends ADD COLUMN coin_bag_checked_at TEXT NOT NULL DEFAULT ''",
		"CREATE INDEX IF NOT EXISTS idx_qq_friends_coin_bag_at ON qq_friends(qq_binding_id, has_pet, coin_bag_checked_at)",
		// 好友宠物探测时间：专门记录最近一次确认宠物状态的时间，与 updated_at（好友资料同步时间）解耦。
		// 修复首次刷新/框架节点迁移后，新好友 updated_at 被列表同步写成当天、被“今天已探测”冷却误跳过，
		// 导致整页好友 has_pet 一直为 0、网站刷不出好友宠物。历史行默认空串，下次刷新会重新探测一次。
		"ALTER TABLE qq_friends ADD COLUMN pet_checked_at TEXT NOT NULL DEFAULT ''",
		// 登录模式：1=NT（默认），0=WT；WT 密码登录目前仅支持 Android。
		"ALTER TABLE qq_bindings ADD COLUMN nt INTEGER NOT NULL DEFAULT 1",
		// 当前活动（story_id）已鼓励次数：用于打工/学习每个活动固定鼓励 10 次后停止，
		// 活动开始时重置为 0；不依赖概率。
		"ALTER TABLE pet_auto_control_states ADD COLUMN encourage_count INTEGER NOT NULL DEFAULT 0",
		// 自己福袋独立 10 秒检测的上次检测时间（与好友全量扫描的 last_run 分开）。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_coin_bag_self_last_run_at TEXT",
		// 自动重登熔断：0=可自动重登；1=自动重登失败后已熔断，等待人工上线，期间不再自动重登。
		// 账号上线成功（completeQQLogin）时自动清 0 恢复。
		"ALTER TABLE qq_bindings ADD COLUMN auto_reconnect_blocked INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_bindings ADD COLUMN manual_offline INTEGER NOT NULL DEFAULT 0",
		// 自动给好友清洁：与自动喂好友对称，支持白名单选择好友、每日上限、间隔与洗护用品。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_enabled INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_daily_limit INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_daily_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_interval_seconds INTEGER NOT NULL DEFAULT 60",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_last_run_at TEXT",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_last_friend_qq TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_item TEXT NOT NULL DEFAULT '香皂片'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_whitelist TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_bathe_friend_threshold INTEGER NOT NULL DEFAULT 30",
		// 自动 PK/自动召回：雇佣即召回（冲榜）/ 75%进度延迟召回。
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN recall_on_hire INTEGER NOT NULL DEFAULT 0 CHECK (recall_on_hire IN (0, 1))",
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN recall_on_hire_75 INTEGER NOT NULL DEFAULT 0 CHECK (recall_on_hire_75 IN (0, 1))",
		// 雇佣召回独立检测间隔（秒）：可在 2~20 之间自定义，默认 2。
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN hire_recall_interval INTEGER NOT NULL DEFAULT 2 CHECK (hire_recall_interval >= 2 AND hire_recall_interval <= 20)",
		// 宠物头像（get_user_pet 的 profile.field_3）：排行榜展示宠物图片。
		"ALTER TABLE pet_profiles ADD COLUMN avatar_url TEXT NOT NULL DEFAULT ''",
		// 每日分享领金币：把 Ark 卡片作为好友消息发给本号自身后上报并领取。开关 + 上次执行时间（RFC3339）。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_daily_share_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_daily_share_enabled IN (0, 1))",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_daily_share_last_run_at TEXT",
		// 摸一摸火花好友：每日遍历有火花的好友，先取真实 pet_id 再摸，系统可能奖励摸的人金币/心情。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_touch_friend_enabled INTEGER NOT NULL DEFAULT 0 CHECK (auto_touch_friend_enabled IN (0, 1))",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_touch_friend_last_run_at TEXT",
		// 雇佣指定好友名单（JSON 数组）：为空随机雇佣，非空只雇名单内好友。
		"ALTER TABLE pet_auto_control_configs ADD COLUMN auto_hire_whitelist TEXT NOT NULL DEFAULT '[]'",
		// 好友软删除对账：连续缺席次数与首次缺席时间，避免节点返回部分列表时一次性硬删有效好友。
		"ALTER TABLE qq_friends ADD COLUMN missing_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_friends ADD COLUMN missing_since TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE qq_friend_refresh_states ADD COLUMN job_token TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE qq_friend_refresh_states ADD COLUMN received_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_friend_refresh_states ADD COLUMN saved_count INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE qq_friend_refresh_states ADD COLUMN stored_count INTEGER NOT NULL DEFAULT 0",
		// 指定好友雇佣：每好友每日累计被雇佣秒数与所属日期，满 4 小时当天不再雇佣。
		"ALTER TABLE qq_friends ADD COLUMN hire_seconds_date TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE qq_friends ADD COLUMN hire_seconds_today INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN start_restricted_failures INTEGER NOT NULL DEFAULT 0 CHECK (start_restricted_failures BETWEEN 0 AND 3)",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN start_retry_at_ns INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_control_configs ADD COLUMN start_guard_version INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN opponent_mode TEXT NOT NULL DEFAULT 'safe'",
		"ALTER TABLE pet_auto_control_rhythm ADD COLUMN adventure_interval_seconds INTEGER NOT NULL DEFAULT 15",
		"ALTER TABLE pet_auto_pk_configs ADD COLUMN opponent_qq TEXT NOT NULL DEFAULT ''",
        "ALTER TABLE pet_auto_pk_configs ADD COLUMN opponent_whitelist TEXT NOT NULL DEFAULT '[]'",
        "ALTER TABLE pet_auto_pk_configs ADD COLUMN hire_pk_enabled INTEGER NOT NULL DEFAULT 0",
        "ALTER TABLE pet_auto_pk_configs ADD COLUMN hire_pk_friend_qq TEXT NOT NULL DEFAULT ''",
        `UPDATE pet_auto_pk_configs SET opponent_whitelist=json_array(opponent_qq) WHERE opponent_whitelist='[]' AND opponent_qq<>''`,
        "UPDATE pet_auto_pk_configs SET opponent_mode='lower' WHERE opponent_mode='weaker'",

		// 服务重启清扫：上次进程退出时未完成的好友刷新标记为失败，避免僵尸 running 卡住再次刷新。
		"UPDATE qq_friend_refresh_states SET status='failed', message='服务重启，好友刷新已中断，请重新刷新', error='server restarted', finished_at=strftime('%Y-%m-%dT%H:%M:%S+08:00','now','+8 hours'), updated_at=strftime('%Y-%m-%dT%H:%M:%S+08:00','now','+8 hours') WHERE status='running'",
	} {
		if _, err = db.Exec(statement); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	// A pre-existing agent account keeps its wallet and sessions, but no privileged role.
	if _, err = db.Exec("UPDATE users SET role='user' WHERE role='agent'"); err != nil {
		return err
	}
	// 金额单位从「元」一次性换算为「角」（×10），用版本号保证只执行一次。
	return nil
}
