package db

import (
	"context"
	"database/sql"
)

// Settings is a tiny key-value store for global app config the UI toggles at
// runtime (e.g. traffic_capture). Missing keys fall back to caller defaults.

// GetSettingContext returns the stored value and ok=false when the key is unset.
func (d *DB) GetSettingContext(ctx context.Context, key string) (value string, ok bool, err error) {
	err = d.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// GetSetting returns the stored value and ok=false when the key is unset.
func (d *DB) GetSetting(key string) (value string, ok bool, err error) {
	return d.GetSettingContext(context.Background(), key)
}

// SettingKV pairs a settings key with its persisted string value for atomic
// multi-key writes.
type SettingKV struct {
	Key   string
	Value string
}

// GetSettingsContext reads a consistent snapshot of multiple setting keys in
// one query. Unset keys are omitted from the returned map.
func (d *DB) GetSettingsContext(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := d.QueryContext(ctx, `SELECT key, value FROM settings WHERE key = ANY($1)`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// GetSettings reads a consistent snapshot of multiple setting keys in one query.
func (d *DB) GetSettings(keys []string) (map[string]string, error) {
	return d.GetSettingsContext(context.Background(), keys)
}

// SetSettingsContext upserts all provided key-value pairs in one transaction so
// concurrent readers never observe a half-updated multi-key configuration.
func (d *DB) SetSettingsContext(ctx context.Context, entries []SettingKV) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range entries {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, entry.Key, entry.Value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetSettings upserts all provided key-value pairs in one transaction.
func (d *DB) SetSettings(entries []SettingKV) error {
	return d.SetSettingsContext(context.Background(), entries)
}

// SetSettingContext upserts a setting value within ctx.
func (d *DB) SetSettingContext(ctx context.Context, key, value string) error {
	_, err := d.ExecContext(ctx, `
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, value)
	return err
}

// SetSetting upserts a setting value.
func (d *DB) SetSetting(key, value string) error {
	return d.SetSettingContext(context.Background(), key, value)
}

// InsertSettingIfAbsent 只在 key 尚未存在时写入，已存在则原样保留并返回 inserted=false。
// 给 auth.password_hash 这类"只允许首次设置"的键用：判定落在数据库的主键约束上，
// 调用方先 GetSetting 再写的那种检查就只是快速失败路径——读出错或并发撞车时，
// 已有的值也不会被 ON CONFLICT DO UPDATE 顺手覆盖掉。
func (d *DB) InsertSettingIfAbsent(key, value string) (inserted bool, err error) {
	res, err := d.Exec(`
INSERT INTO settings(key, value) VALUES ($1, $2)
ON CONFLICT (key) DO NOTHING`, key, value)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// CompareAndSetSetting replaces a value only while it still matches the value
// the caller authenticated against. Concurrent credential changes cannot
// overwrite one another after their password checks have completed.
func (d *DB) CompareAndSetSetting(key, oldValue, newValue string) (updated bool, err error) {
	res, err := d.Exec(`UPDATE settings SET value=$3, updated_at=now() WHERE key=$1 AND value=$2`, key, oldValue, newValue)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// GetBool returns the boolean setting, or def when unset/unparseable.
func (d *DB) GetBool(key string, def bool) bool {
	v, ok, err := d.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	return v == "true" || v == "1"
}

// SetBool stores a boolean setting as "true"/"false".
func (d *DB) SetBool(key string, val bool) error {
	if val {
		return d.SetSetting(key, "true")
	}
	return d.SetSetting(key, "false")
}
