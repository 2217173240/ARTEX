package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"
)

// DBLog is one persisted backend log row from the server_logs table.
type DBLog struct {
	ID        int64
	CreatedAt time.Time
	Level     string
	Tag       string
	Text      string
}

// InsertLog appends one log line and returns its auto-assigned id.
func (d *DB) InsertLog(level, tag, text string) (int64, error) {
	return d.InsertLogContext(context.Background(), level, tag, text)
}

// InsertLogContext is InsertLog with a caller-provided context.
func (d *DB) InsertLogContext(ctx context.Context, level, tag, text string) (int64, error) {
	var id int64
	err := d.QueryRowContext(ctx,
		"INSERT INTO server_logs(level,tag,text) VALUES($1,$2,$3) RETURNING id",
		level, tag, text,
	).Scan(&id)
	return id, err
}

// LogEntry is one row payload for InsertLogsBatchContext.
type LogEntry struct {
	Level string
	Tag   string
	Text  string
}

// InsertLogsBatchContext appends multiple log lines in a single round-trip and
// returns their auto-assigned ids in the same order as entries.
func (d *DB) InsertLogsBatchContext(ctx context.Context, entries []LogEntry) ([]int64, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) == 1 {
		id, err := d.InsertLogContext(ctx, entries[0].Level, entries[0].Tag, entries[0].Text)
		if err != nil {
			return nil, err
		}
		return []int64{id}, nil
	}
	levels := make([]string, len(entries))
	tags := make([]string, len(entries))
	texts := make([]string, len(entries))
	for i, e := range entries {
		levels[i] = e.Level
		tags[i] = e.Tag
		texts[i] = e.Text
	}
	rows, err := d.QueryContext(ctx,
		`INSERT INTO server_logs(level, tag, text)
		 SELECT t.level, t.tag, t.text
		 FROM unnest($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS t(level, tag, text, ord)
		 ORDER BY t.ord
		 RETURNING id`,
		levels, tags, texts,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0, len(entries))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) != len(entries) {
		return nil, fmt.Errorf("batch log insert returned %d ids for %d entries", len(ids), len(entries))
	}
	return ids, nil
}

func scanDBLog(rows *sql.Rows) (*DBLog, error) {
	l := &DBLog{}
	err := rows.Scan(&l.ID, &l.CreatedAt, &l.Level, &l.Tag, &l.Text)
	return l, err
}

// RecentLogs returns the most recent limit rows, oldest-first.
func (d *DB) RecentLogs(limit int) ([]*DBLog, error) {
	return d.RecentLogsContext(context.Background(), limit)
}

// RecentLogsContext is RecentLogs with a caller-provided context.
func (d *DB) RecentLogsContext(ctx context.Context, limit int) ([]*DBLog, error) {
	return d.logsOldestFirst(ctx,
		`SELECT id, created_at, level, tag, text
		   FROM server_logs
		  ORDER BY id DESC
		  LIMIT $1`, limit)
}

// ListLogsBefore returns up to limit rows with id < beforeID, oldest-first.
func (d *DB) ListLogsBefore(beforeID int64, limit int) ([]*DBLog, error) {
	return d.ListLogsBeforeContext(context.Background(), beforeID, limit)
}

// ListLogsBeforeContext is ListLogsBefore with a caller-provided context.
func (d *DB) ListLogsBeforeContext(ctx context.Context, beforeID int64, limit int) ([]*DBLog, error) {
	return d.logsOldestFirst(ctx,
		`SELECT id, created_at, level, tag, text
		   FROM server_logs
		  WHERE id < $1
		  ORDER BY id DESC
		  LIMIT $2`, beforeID, limit)
}

func (d *DB) logsOldestFirst(ctx context.Context, q string, args ...any) ([]*DBLog, error) {
	out, err := queryListContext(ctx, d, scanDBLog, q, args...)
	if err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}
