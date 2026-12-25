package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// CompleteTaskArchive performs the hot-store compaction only after the external
// package has been fully written and checksummed. The task/exploration rows remain
// as minimal ID stubs; all heavyweight task-owned rows move into the package.
func (d *DB) CompleteTaskArchive(
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	archivePath, sha256 string,
	originalSize, compressedSize int64,
) error {
	if snapshot == nil || snapshot.FormatVersion != TaskArchiveFormatVersion {
		return ErrTaskArchiveFormatMismatch
	}
	countsRaw, err := json.Marshal(snapshot.DataCounts)
	if err != nil {
		return err
	}
	statsRaw, err := json.Marshal(snapshot.AggregateStats)
	if err != nil {
		return err
	}
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return err
	}
	if state != Archiving || taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return fmt.Errorf("%w: archive snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	if err := ensureTaskRetestsQuiescent(tx, taskID); err != nil {
		return err
	}
	var dependent int64
	err = tx.QueryRow(`SELECT child.id FROM task_relations relation
JOIN tasks child ON child.id=relation.task_id AND child.deleted_at IS NULL
WHERE relation.source_task_id=$1 LIMIT 1`, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDependent, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	taskIDText := strconv.FormatInt(taskID, 10)
	if _, err := tx.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, taskIDText); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM llm_records WHERE task_id=$1`, taskIDText); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM llm_usage WHERE task_id=$1 OR exploration_id=$2`, taskIDText, expID); err != nil {
		return err
	}
	for _, table := range []string{"skill_usage", "tool_usage"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE task_id=$1 OR exploration_id=$2`, taskID, expID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM side_question_sessions WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	if err := validateTaskCaseOwnership(tx, taskID); err != nil {
		return err
	}
	// Remove membership before findings. Its delete trigger may add history, so
	// remove events afterwards and then the case itself in this transaction.
	for _, query := range []string{
		`DELETE FROM finding_case_members WHERE case_id IN (SELECT id FROM finding_cases WHERE task_id=$1)`,
		`DELETE FROM finding_case_events WHERE case_id IN (SELECT id FROM finding_cases WHERE task_id=$1)`,
		`DELETE FROM finding_cases WHERE task_id=$1`,
		`DELETE FROM finding_case_review_runs WHERE task_id=$1`,
	} {
		if _, err := tx.Exec(query, taskID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM findings WHERE task_id=$1`, taskID); err != nil {
		return err
	}
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`DELETE FROM task_relations WHERE task_id=$1 OR source_task_id=$1`, []any{taskID}},
		{`DELETE FROM task_asset_links WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_llm_profiles WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_scope WHERE task_id=$1`, []any{taskID}},
		{`DELETE FROM task_constraints WHERE exploration_id=$1`, []any{expID}},
		{`DELETE FROM activity WHERE exploration_id=$1`, []any{expID}},
	} {
		if _, err := tx.Exec(statement.query, statement.args...); err != nil {
			return err
		}
	}
	// Prevent task/asset ownership from changing while anchors cascade and exclusivity is rechecked.
	if _, err := tx.Exec(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM exploration_nodes WHERE exploration_id=$1`, expID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE assets SET task_ids=array_remove(task_ids,$1) WHERE $1=ANY(task_ids)`, taskID); err != nil {
		return err
	}
	if len(snapshot.ExclusiveAssetIDs) > 0 {
		if _, err := tx.Exec(`DELETE FROM assets asset
WHERE asset.id=ANY($2::bigint[]) AND asset.company_id IS NULL
AND NOT EXISTS (SELECT 1 FROM tasks task WHERE task.id<>$1 AND task.deleted_at IS NULL AND task.id=ANY(asset.task_ids))
AND NOT EXISTS (
 SELECT 1 FROM exploration_anchors anchor JOIN exploration_nodes node ON node.id=anchor.node_id
 JOIN tasks task ON task.exploration_id=node.exploration_id
 WHERE anchor.asset_id=asset.id AND task.id<>$1 AND task.deleted_at IS NULL
)`, taskID, snapshot.ExclusiveAssetIDs); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE explorations SET description='',goal='',status='open' WHERE id=$1`, expID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tasks SET
 name='',category_id=NULL,description='',goal='',paused=true,pause_origin='manual',queued=false,queued_at=NULL,queue_mode='',
 llm_profile_id=NULL,active_llm_profile_id=NULL,llm_chain_revision=llm_chain_revision+1,
 company_id=NULL,parent_ref=NULL,timeout_seconds=0,coverage_enabled=true,pinned_at=NULL,
 first_run_at=NULL,deadline_at=NULL,archived_at=now(),deleted_at=now()
WHERE id=$1`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE task_archives SET
	 state=$2,phase='ready',progress=100,error='',archive_path=$3,sha256=$4,
	 original_size=$5,compressed_size=$6,data_counts=$7,aggregate_stats=$8,
	 format_version=$9,archived_at=now(),warnings='[]'
WHERE id=$1`, archiveID, ArchiveReady, archivePath, sha256, originalSize, compressedSize,
		string(countsRaw), string(statsRaw), snapshot.FormatVersion); err != nil {
		return err
	}
	return tx.Commit()
}

// RestoreTaskArchive restores PostgreSQL rows from a verified manifest. It is
// idempotent for accounting/traffic retry scenarios and returns non-fatal
// warnings for global objects that intentionally are not recreated.
func (d *DB) RestoreTaskArchive(archiveID int64, snapshot *TaskArchiveSnapshot, remainingTimeoutSeconds int64) ([]string, error) {
	return d.restoreTaskArchive(context.Background(), archiveID, snapshot, remainingTimeoutSeconds, nil, nil)
}

// RestoreTaskArchiveWithLLMRecords restores a v2 package whose heavyweight LLM
// record history is stored as a sequence of JSON objects outside manifest.json.
func (d *DB) RestoreTaskArchiveWithLLMRecords(
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
) ([]string, error) {
	if llmRecords == nil {
		return nil, errors.New("nil streamed LLM record reader")
	}
	return d.restoreTaskArchive(context.Background(), archiveID, snapshot, remainingTimeoutSeconds, llmRecords, nil)
}

// RestoreTaskArchiveWithEvidence coordinates schemaMigrationLockKey (rank 1)
// and findingEvidenceLockKey (rank 2) inside a single transaction so evidence
// bodies are installed and pinned until metadata commits without inverting lock
// order or holding two connections simultaneously.
func (d *DB) RestoreTaskArchiveWithEvidence(
	ctx context.Context,
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
	installEvidence func() error,
) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return d.restoreTaskArchive(ctx, archiveID, snapshot, remainingTimeoutSeconds, llmRecords, installEvidence)
}

func (d *DB) restoreTaskArchive(
	ctx context.Context,
	archiveID int64,
	snapshot *TaskArchiveSnapshot,
	remainingTimeoutSeconds int64,
	llmRecords io.Reader,
	installEvidence func() error,
) ([]string, error) {
	if snapshot == nil || !IsTaskArchiveFormatSupported(snapshot.FormatVersion) {
		return nil, ErrTaskArchiveFormatMismatch
	}
	streamedLLMRecords := snapshot.StreamedTables["llm_records"]
	if (len(snapshot.StreamedTables) > 0 && snapshot.FormatVersion < 2) ||
		len(snapshot.StreamedTables) > 1 ||
		(len(snapshot.StreamedTables) == 1 && streamedLLMRecords != TaskArchiveLLMRecordsPath) {
		return nil, fmt.Errorf("%w: unsupported streamed table metadata", ErrTaskArchiveFormatMismatch)
	}
	if streamedLLMRecords != "" && llmRecords == nil {
		return nil, fmt.Errorf("%w: streamed LLM records are missing", ErrTaskArchiveFormatMismatch)
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return nil, err
	}
	if installEvidence != nil {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, findingEvidenceLockKey); err != nil {
			return nil, err
		}
		if err := installEvidence(); err != nil {
			return nil, err
		}
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return nil, err
	}
	if state != Restoring || taskID != snapshot.TaskID || expID != snapshot.ExplorationID {
		return nil, fmt.Errorf("%w: restore snapshot identity/state mismatch", ErrTaskArchiveState)
	}
	warnings := []string{}
	assetMap, assetWarnings, err := restoreArchiveAssets(tx, taskID, snapshot.Tables["assets"])
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, assetWarnings...)

	// The task row exists as an archived stub. Restore its global references only
	// when the current instance still owns them; never recreate categories/profiles.
	taskRows, err := decodeArchiveRows(snapshot.Tables["tasks"])
	if err != nil || len(taskRows) != 1 {
		return nil, fmt.Errorf("restore task row: expected one row: %w", err)
	}
	taskRow := taskRows[0]
	if _, present := snapshot.Tables["finding_retests"]; !present {
		taskRow["retest_history_complete"] = false
	} else if taskRow["retest_history_complete"] == nil {
		taskRow["retest_history_complete"] = true
	}
	categoryID, _ := jsonInt64(taskRow["category_id"])
	if categoryID > 0 && !rowExists(tx, "task_categories", categoryID) {
		taskRow["category_id"] = nil
		warnings = append(warnings, fmt.Sprintf("任务分类 %d 已删除，已恢复为未分类", categoryID))
	}
	companyID, _ := jsonInt64(taskRow["company_id"])
	if companyID > 0 && !rowExists(tx, "companies", companyID) {
		taskRow["company_id"] = nil
		warnings = append(warnings, fmt.Sprintf("任务企业 %d 已删除，企业关联已跳过", companyID))
	}
	for _, key := range []string{"llm_profile_id", "active_llm_profile_id"} {
		profileID, _ := jsonInt64(taskRow[key])
		if profileID > 0 && !rowExists(tx, "llm_profiles", profileID) {
			taskRow[key] = nil
			warnings = append(warnings, fmt.Sprintf("LLM 配置 %d 已删除，已从任务配置中移除", profileID))
		}
	}
	if err := restoreExplorationStub(tx, snapshot.Tables["explorations"], expID); err != nil {
		return nil, err
	}
	if err := restoreTaskStub(tx, taskRow, taskID, remainingTimeoutSeconds); err != nil {
		return nil, err
	}

	remappedTables, err := remapArchiveAssetReferences(snapshot.Tables, assetMap)
	if err != nil {
		return nil, err
	}
	remappedTables["findings"], err = normalizeArchivedFindingVersions(remappedTables["findings"])
	if err != nil {
		return nil, err
	}
	// Insert graph rows in foreign-key order. The archived stub has no graph rows,
	// so an ID conflict signals external corruption and must stop the restore.
	for _, table := range []string{"exploration_nodes", "exploration_edges", "exploration_anchors", "task_constraints", "activity"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if warning, err := restoreTaskRelations(tx, taskID, remappedTables["task_relations"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	for _, table := range []string{"side_question_sessions", "side_question_requests"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if warning, err := restoreTaskScopes(tx, remappedTables["task_scope"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	if warning, err := restoreTaskLLMProfiles(tx, remappedTables["task_llm_profiles"]); err != nil {
		return nil, err
	} else {
		warnings = append(warnings, warning...)
	}
	for _, table := range []string{"task_asset_links", "findings"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if retestWarnings, err := restoreFindingRetestsTx(tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding retests: %w", err)
	} else {
		warnings = append(warnings, retestWarnings...)
	}
	if err := restoreFindingNotesTx(tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding notes: %w", err)
	}
	if err := restoreFindingCasesTx(tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding cases: %w", err)
	}
	if err := restoreFindingTrafficTx(tx, snapshot); err != nil {
		return nil, fmt.Errorf("restore finding traffic: %w", err)
	}
	if streamedLLMRecords != "" {
		count, err := insertArchiveJSONSequenceRows(tx, "llm_records", llmRecords)
		if err != nil {
			return nil, fmt.Errorf("restore llm_records: %w", err)
		}
		if expected := snapshot.DataCounts["llm_records"]; count != expected {
			return nil, fmt.Errorf("restore llm_records: row count %d does not match manifest %d", count, expected)
		}
	} else if err := insertArchiveRows(tx, "llm_records", remappedTables["llm_records"]); err != nil {
		return nil, fmt.Errorf("restore llm_records: %w", err)
	}
	for _, table := range []string{"llm_usage", "skill_usage", "tool_usage"} {
		if err := insertArchiveRows(tx, table, remappedTables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	if err := restoreInterceptRows(tx, remappedTables["intercept_pending"]); err != nil {
		return nil, err
	}
	warningsRaw, _ := json.Marshal(warnings)
	if _, err := tx.Exec(`UPDATE task_archives SET warnings=$2,phase='database_restored',progress=85,error='' WHERE id=$1`, archiveID, string(warningsRaw)); err != nil {
		return nil, err
	}
	return warnings, tx.Commit()
}

func restoreExplorationStub(tx *sql.Tx, raw json.RawMessage, expID int64) error {
	_, err := tx.Exec(`UPDATE explorations current SET
 description=archived.description,goal=archived.goal,status=archived.status,
 created_at=archived.created_at,updated_at=archived.updated_at
FROM json_populate_record(NULL::explorations,$2::json) archived
WHERE current.id=$1 AND archived.id=$1`, expID, string(firstArchiveRow(raw)))
	return err
}

func restoreTaskStub(tx *sql.Tx, row map[string]any, taskID, remaining int64) error {
	// Supported historical packages predate pause origin. Restore a paused task
	// as a manual pause so a retained calendar binding cannot start it.
	if row["pause_origin"] == nil {
		row["pause_origin"] = ""
	}
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE tasks current SET
 name=archived.name,category_id=archived.category_id,description=archived.description,goal=archived.goal,
 status=archived.status,paused=archived.paused,
 pause_origin=CASE WHEN archived.paused THEN 'manual' ELSE '' END,
 queued=false,queued_at=NULL,queue_mode='',
 llm_profile_id=archived.llm_profile_id,active_llm_profile_id=archived.active_llm_profile_id,
 llm_chain_revision=archived.llm_chain_revision,company_id=archived.company_id,parent_ref=archived.parent_ref,
 timeout_seconds=archived.timeout_seconds,plan_heartbeat_seconds=archived.plan_heartbeat_seconds,
 coverage_enabled=archived.coverage_enabled,pinned_at=archived.pinned_at,first_run_at=archived.first_run_at,
 retest_history_complete=archived.retest_history_complete,
 deadline_at=CASE WHEN archived.paused AND $3>0 THEN now()+make_interval(secs=>$3::double precision)
                  ELSE archived.deadline_at END,
 deleted_at=NULL,archived_at=NULL,completed_at=archived.completed_at,
 created_at=archived.created_at,updated_at=archived.updated_at
FROM json_populate_record(NULL::tasks,$2::json) archived
WHERE current.id=$1 AND archived.id=$1`, taskID, string(raw), remaining)
	return err
}

func firstArchiveRow(raw json.RawMessage) json.RawMessage {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return json.RawMessage("{}")
	}
	return rows[0]
}

func decodeArchiveRows(raw json.RawMessage) ([]map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var rows []map[string]any
	if err := decoder.Decode(&rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func rowExists(tx *sql.Tx, table string, id int64) bool {
	if table != "task_categories" && table != "llm_profiles" && table != "companies" && table != "tasks" && table != "assets" {
		return false
	}
	var exists bool
	_ = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=$1)`, id).Scan(&exists)
	return exists
}

func insertArchiveRows(tx *sql.Tx, table string, raw json.RawMessage) error {
	// json_populate_recordset inserts NULL for absent columns, bypassing SQL
	// defaults. Supply fields introduced after supported archives were written.
	if (table == "exploration_nodes" || table == "side_question_sessions" || table == "side_question_requests") && len(raw) > 0 {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return err
		}
		field := "memory"
		fallback := json.RawMessage(`{}`)
		switch table {
		case "exploration_nodes":
			field = "content_version"
			fallback = json.RawMessage(`0`)
		case "side_question_requests":
			field = "context_info"
		}
		for _, row := range rows {
			if row == nil {
				return errors.New("archive row must be a JSON object")
			}
			// content_version has always been NOT NULL since its introduction;
			// only an absent historical field may receive the schema default.
			if _, present := row[field]; !present || (table != "exploration_nodes" && string(row[field]) == "null") {
				row[field] = fallback
			}
		}
		var err error
		raw, err = json.Marshal(rows)
		if err != nil {
			return err
		}
	}
	allowed := map[string]bool{
		"exploration_nodes": true, "exploration_edges": true, "exploration_anchors": true,
		"task_constraints": true, "activity": true, "task_asset_links": true, "findings": true, "finding_notes": true,
		"llm_records": true, "llm_usage": true, "skill_usage": true, "tool_usage": true,
		"side_question_sessions": true, "side_question_requests": true,
	}
	if !allowed[table] {
		return fmt.Errorf("archive restore table %q is not allowed", table)
	}
	if rawRowCount(raw) == 0 {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO `+table+` SELECT * FROM json_populate_recordset(NULL::`+table+`,$1::json)`, string(raw))
	return err
}

const (
	archiveStreamChunkRows  = 256
	archiveStreamChunkBytes = 4 << 20
)

func insertArchiveJSONSequenceRows(tx *sql.Tx, table string, reader io.Reader) (int64, error) {
	if table != "llm_records" {
		return 0, fmt.Errorf("archive streamed restore table %q is not allowed", table)
	}
	statement, err := tx.Prepare(`INSERT INTO llm_records SELECT * FROM json_populate_recordset(NULL::llm_records,$1::json)`)
	if err != nil {
		return 0, err
	}
	defer statement.Close()
	decoder := json.NewDecoder(reader)
	var (
		count     int64
		chunkRows int
		buf       bytes.Buffer
	)
	flush := func() error {
		if chunkRows == 0 {
			return nil
		}
		buf.WriteByte(']')
		if _, err := statement.Exec(buf.String()); err != nil {
			return err
		}
		buf.Reset()
		chunkRows = 0
		return nil
	}
	for {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return 0, err
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return 0, errors.New("streamed archive row must be a JSON object")
		}
		if chunkRows == 0 {
			buf.WriteByte('[')
		} else {
			buf.WriteByte(',')
		}
		buf.Write(trimmed)
		chunkRows++
		count++
		if chunkRows >= archiveStreamChunkRows || buf.Len() >= archiveStreamChunkBytes {
			if err := flush(); err != nil {
				return 0, err
			}
		}
	}
	if err := flush(); err != nil {
		return 0, err
	}
	return count, nil
}

func queryExistingIDs(tx *sql.Tx, table string, ids []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(`SELECT id FROM `+table+` WHERE id = ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func allocateSequenceIDs(tx *sql.Tx, table string, n int) ([]int64, error) {
	if n <= 0 {
		return nil, nil
	}
	rows, err := tx.Query(`SELECT nextval(pg_get_serial_sequence($1,'id')) FROM generate_series(1,$2)`, table, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]int64, 0, n)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func advanceTableSequence(tx *sql.Tx, table string, minVal int64) error {
	if minVal < 1 {
		minVal = 1
	}
	_, err := tx.Exec(
		`SELECT setval(pg_get_serial_sequence('`+table+`','id'), GREATEST((SELECT COALESCE(max(id),1) FROM `+table+`), (SELECT last_value FROM `+table+`_id_seq), $1::bigint))`,
		minVal,
	)
	return err
}

func batchLookupArchiveAssetNaturalIDs(tx *sql.Tx, rows []map[string]any) ([]int64, error) {
	found := make([]int64, len(rows))
	strVal := func(row map[string]any, key string) string {
		value, _ := row[key].(string)
		return value
	}
	var (
		rdIdx, ipIdx, subIdx, appBundleIdx, appNameIdx, svcHTTPIdx, svcOtherIdx, epIdx []int
	)
	for i, row := range rows {
		typeName, _ := row["type"].(string)
		switch typeName {
		case "root_domain":
			rdIdx = append(rdIdx, i)
		case "ip":
			ipIdx = append(ipIdx, i)
		case "subdomain":
			subIdx = append(subIdx, i)
		case "app":
			if strVal(row, "bundle_id") != "" {
				appBundleIdx = append(appBundleIdx, i)
			} else {
				appNameIdx = append(appNameIdx, i)
			}
		case "service":
			if strVal(row, "service_type") == "http" {
				svcHTTPIdx = append(svcHTTPIdx, i)
			} else {
				svcOtherIdx = append(svcOtherIdx, i)
			}
		case "endpoint":
			epIdx = append(epIdx, i)
		default:
			return nil, fmt.Errorf("unsupported archived asset type %q", typeName)
		}
	}
	scanMatches := func(query string, args ...any) error {
		rs, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var idx int
			var id int64
			if err := rs.Scan(&idx, &id); err != nil {
				return err
			}
			found[idx] = id
		}
		return rs.Err()
	}
	if len(rdIdx) > 0 {
		keys := make([]string, len(rdIdx))
		for k, i := range rdIdx {
			keys[k] = strVal(rows[i], "domain")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[]) AS q(idx, domain) JOIN assets a ON a.type='root_domain' AND a.domain=q.domain`, rdIdx, keys); err != nil {
			return nil, err
		}
	}
	if len(ipIdx) > 0 {
		keys := make([]string, len(ipIdx))
		for k, i := range ipIdx {
			keys[k] = strVal(rows[i], "ip")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[]) AS q(idx, ip) JOIN assets a ON a.type='ip' AND a.ip=q.ip`, ipIdx, keys); err != nil {
			return nil, err
		}
	}
	if len(subIdx) > 0 {
		domains := make([]string, len(subIdx))
		recs := make([]string, len(subIdx))
		for k, i := range subIdx {
			domains[k] = strVal(rows[i], "domain")
			recs[k] = strVal(rows[i], "record_type")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[], $3::text[]) AS q(idx, domain, rec) JOIN assets a ON a.type='subdomain' AND a.domain=q.domain AND COALESCE(a.record_type,'')=q.rec`, subIdx, domains, recs); err != nil {
			return nil, err
		}
	}
	if len(appBundleIdx) > 0 {
		keys := make([]string, len(appBundleIdx))
		for k, i := range appBundleIdx {
			keys[k] = strVal(rows[i], "bundle_id")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[]) AS q(idx, bundle_id) JOIN assets a ON a.type='app' AND a.bundle_id=q.bundle_id`, appBundleIdx, keys); err != nil {
			return nil, err
		}
	}
	if len(appNameIdx) > 0 {
		keys := make([]string, len(appNameIdx))
		for k, i := range appNameIdx {
			keys[k] = strVal(rows[i], "app_name")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[]) AS q(idx, app_name) JOIN assets a ON a.type='app' AND a.bundle_id IS NULL AND a.app_name=q.app_name`, appNameIdx, keys); err != nil {
			return nil, err
		}
	}
	if len(svcHTTPIdx) > 0 {
		keys := make([]string, len(svcHTTPIdx))
		for k, i := range svcHTTPIdx {
			keys[k] = strVal(rows[i], "url")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[]) AS q(idx, url) JOIN assets a ON a.type='service' AND a.service_type='http' AND a.url=q.url`, svcHTTPIdx, keys); err != nil {
			return nil, err
		}
	}
	if len(svcOtherIdx) > 0 {
		domains := make([]string, len(svcOtherIdx))
		ips := make([]string, len(svcOtherIdx))
		ports := make([]int64, len(svcOtherIdx))
		names := make([]string, len(svcOtherIdx))
		for k, i := range svcOtherIdx {
			domains[k] = strVal(rows[i], "domain")
			ips[k] = strVal(rows[i], "ip")
			ports[k], _ = jsonInt64(rows[i]["port"])
			names[k] = strVal(rows[i], "service_name")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[], $3::text[], $4::bigint[], $5::text[]) AS q(idx, domain, ip, port, sname) JOIN assets a ON a.type='service' AND a.service_type='other' AND COALESCE(a.domain,'')=q.domain AND COALESCE(a.ip,'')=q.ip AND a.port=q.port AND a.service_name=q.sname`, svcOtherIdx, domains, ips, ports, names); err != nil {
			return nil, err
		}
	}
	if len(epIdx) > 0 {
		urls := make([]string, len(epIdx))
		methods := make([]string, len(epIdx))
		for k, i := range epIdx {
			urls[k] = strVal(rows[i], "url")
			methods[k] = strVal(rows[i], "method")
		}
		if err := scanMatches(`SELECT q.idx, a.id FROM unnest($1::int[], $2::text[], $3::text[]) AS q(idx, url, method) JOIN assets a ON a.type='endpoint' AND a.url=q.url AND a.method=q.method`, epIdx, urls, methods); err != nil {
			return nil, err
		}
	}
	return found, nil
}

func restoreArchiveAssets(tx *sql.Tx, taskID int64, raw json.RawMessage) (map[int64]int64, []string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, nil, err
	}
	mapping := make(map[int64]int64, len(rows))
	warnings := []string{}
	if len(rows) == 0 {
		return mapping, warnings, nil
	}
	oldIDs := make([]int64, len(rows))
	companySet := map[int64]bool{}
	companyIDs := make([]int64, 0)
	for i, row := range rows {
		oldID, ok := jsonInt64(row["id"])
		if !ok || oldID <= 0 {
			return nil, nil, errors.New("archived asset has invalid id")
		}
		oldIDs[i] = oldID
		if cid, ok := jsonInt64(row["company_id"]); ok && cid > 0 && !companySet[cid] {
			companySet[cid] = true
			companyIDs = append(companyIDs, cid)
		}
	}
	validCompanies, err := queryExistingIDs(tx, "companies", companyIDs)
	if err != nil {
		return nil, nil, err
	}
	for i, row := range rows {
		if cid, ok := jsonInt64(row["company_id"]); ok && cid > 0 && !validCompanies[cid] {
			row["company_id"] = nil
			row["company_source"] = "explicit"
			warnings = append(warnings, fmt.Sprintf("资产 %d 的企业 %d 已删除，已恢复为未归属", oldIDs[i], cid))
		}
	}
	existingByNatural, err := batchLookupArchiveAssetNaturalIDs(tx, rows)
	if err != nil {
		return nil, nil, err
	}
	occupiedIDs, err := queryExistingIDs(tx, "assets", oldIDs)
	if err != nil {
		return nil, nil, err
	}

	var updateIDs []int64
	updateSet := map[int64]bool{}
	markUpdate := func(id int64) {
		if !updateSet[id] {
			updateSet[id] = true
			updateIDs = append(updateIDs, id)
		}
	}
	type pendingAsset struct {
		oldID     int64
		candidate int64
		row       map[string]any
	}
	var freeBatch, collideBatch []pendingAsset
	for i, row := range rows {
		oldID := oldIDs[i]
		if existing := existingByNatural[i]; existing > 0 {
			mapping[oldID] = existing
			markUpdate(existing)
			continue
		}
		row["task_ids"] = mergeJSONTaskID(row["task_ids"], taskID)
		if occupiedIDs[oldID] {
			collideBatch = append(collideBatch, pendingAsset{oldID: oldID, row: row})
		} else {
			freeBatch = append(freeBatch, pendingAsset{oldID: oldID, candidate: oldID, row: row})
		}
	}
	insertBatch := func(batch []pendingAsset) error {
		if len(batch) == 0 {
			return nil
		}
		payload := make([]map[string]any, len(batch))
		for i, item := range batch {
			payload[i] = item.row
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		rs, err := tx.Query(`INSERT INTO assets SELECT * FROM json_populate_recordset(NULL::assets,$1::json) ON CONFLICT DO NOTHING RETURNING id`, string(encoded))
		if err != nil {
			return err
		}
		inserted := make(map[int64]bool, len(batch))
		for rs.Next() {
			var id int64
			if err := rs.Scan(&id); err != nil {
				rs.Close()
				return err
			}
			inserted[id] = true
		}
		err = rs.Err()
		rs.Close()
		if err != nil {
			return err
		}
		for _, item := range batch {
			if inserted[item.candidate] {
				mapping[item.oldID] = item.candidate
				continue
			}
			existing, found, findErr := findArchiveAssetNaturalID(tx, item.row)
			if findErr != nil || !found {
				return errors.Join(findErr, fmt.Errorf("could not restore asset %d", item.oldID))
			}
			mapping[item.oldID] = existing
			markUpdate(existing)
		}
		return nil
	}
	if err := insertBatch(freeBatch); err != nil {
		return nil, nil, err
	}
	if len(collideBatch) > 0 {
		if err := advanceTableSequence(tx, "assets", 1); err != nil {
			return nil, nil, err
		}
		newIDs, err := allocateSequenceIDs(tx, "assets", len(collideBatch))
		if err != nil {
			return nil, nil, err
		}
		for i := range collideBatch {
			collideBatch[i].candidate = newIDs[i]
			collideBatch[i].row["id"] = newIDs[i]
			warnings = append(warnings, fmt.Sprintf("资产 ID %d 已被占用，恢复为 %d", collideBatch[i].oldID, newIDs[i]))
		}
		if err := insertBatch(collideBatch); err != nil {
			return nil, nil, err
		}
	}
	if len(updateIDs) > 0 {
		if _, err := tx.Exec(`UPDATE assets SET task_ids=CASE WHEN $1=ANY(task_ids) THEN task_ids ELSE array_append(task_ids,$1) END WHERE id = ANY($2::bigint[])`, taskID, updateIDs); err != nil {
			return nil, nil, err
		}
	}
	return mapping, warnings, nil
}

func mergeJSONTaskID(value any, taskID int64) []int64 {
	out := []int64{}
	seen := map[int64]bool{}
	if values, ok := value.([]any); ok {
		for _, item := range values {
			if id, ok := jsonInt64(item); ok && id > 0 && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	if !seen[taskID] {
		out = append(out, taskID)
	}
	return out
}

func findArchiveAssetNaturalID(tx *sql.Tx, row map[string]any) (int64, bool, error) {
	typeName, _ := row["type"].(string)
	stringValue := func(key string) string {
		value, _ := row[key].(string)
		return value
	}
	var query string
	var args []any
	switch typeName {
	case "root_domain":
		query, args = `SELECT id FROM assets WHERE type='root_domain' AND domain=$1`, []any{stringValue("domain")}
	case "ip":
		query, args = `SELECT id FROM assets WHERE type='ip' AND ip=$1`, []any{stringValue("ip")}
	case "subdomain":
		query, args = `SELECT id FROM assets WHERE type='subdomain' AND domain=$1 AND COALESCE(record_type,'')=$2`, []any{stringValue("domain"), stringValue("record_type")}
	case "app":
		if bundle := stringValue("bundle_id"); bundle != "" {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id=$1`, []any{bundle}
		} else {
			query, args = `SELECT id FROM assets WHERE type='app' AND bundle_id IS NULL AND app_name=$1`, []any{stringValue("app_name")}
		}
	case "service":
		if stringValue("service_type") == "http" {
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='http' AND url=$1`, []any{stringValue("url")}
		} else {
			port, _ := jsonInt64(row["port"])
			query, args = `SELECT id FROM assets WHERE type='service' AND service_type='other' AND COALESCE(domain,'')=$1 AND COALESCE(ip,'')=$2 AND port=$3 AND service_name=$4`, []any{stringValue("domain"), stringValue("ip"), port, stringValue("service_name")}
		}
	case "endpoint":
		query, args = `SELECT id FROM assets WHERE type='endpoint' AND url=$1 AND method=$2`, []any{stringValue("url"), stringValue("method")}
	default:
		return 0, false, fmt.Errorf("unsupported archived asset type %q", typeName)
	}
	var id int64
	err := tx.QueryRow(query, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if legacyURL := explicitDefaultPortURL(stringValue("url")); legacyURL != "" {
			if typeName == "service" && stringValue("service_type") == "http" {
				err = tx.QueryRow(`SELECT id FROM assets WHERE type='service' AND service_type='http' AND url=$1`, legacyURL).Scan(&id)
			} else if typeName == "endpoint" {
				err = tx.QueryRow(`SELECT id FROM assets WHERE type='endpoint' AND url=$1 AND method=$2`, legacyURL, stringValue("method")).Scan(&id)
			}
			if err == nil {
				if _, upErr := tx.Exec(`UPDATE assets SET url=$1 WHERE id=$2`, stringValue("url"), id); upErr != nil {
					return 0, false, upErr
				}
				return id, true, nil
			}
			if errors.Is(err, sql.ErrNoRows) {
				return 0, false, nil
			}
			return 0, false, err
		}
		return 0, false, nil
	}
	return id, err == nil, err
}

func remapArchiveAssetReferences(tables map[string]json.RawMessage, mapping map[int64]int64) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(tables))
	for name, raw := range tables {
		out[name] = raw
	}
	for _, table := range []string{"exploration_anchors", "task_asset_links"} {
		rows, err := decodeArchiveRows(tables[table])
		if err != nil {
			return nil, err
		}
		parentKey := "node_id"
		if table == "task_asset_links" {
			parentKey = "task_id"
		}
		type compositeKey struct {
			parent int64
			asset  int64
		}
		seen := make(map[compositeKey]int, len(rows))
		deduped := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			assetID, okAsset := jsonInt64(row["asset_id"])
			if okAsset {
				if replacement, exists := mapping[assetID]; exists {
					row["asset_id"] = replacement
					assetID = replacement
				}
			}
			parentID, okParent := jsonInt64(row[parentKey])
			if okParent && okAsset {
				k := compositeKey{parent: parentID, asset: assetID}
				if idx, dup := seen[k]; dup {
					if table == "task_asset_links" {
						// Prefer explicit provenance over a bare system row when
						// two legacy asset IDs collapse onto one canonical asset.
						prevSrc, _ := deduped[idx]["source"].(string)
						curSrc, _ := row["source"].(string)
						if (prevSrc == "" || prevSrc == "system") && curSrc != "" && curSrc != "system" {
							deduped[idx] = row
						}
					}
					continue
				}
				seen[k] = len(deduped)
			}
			deduped = append(deduped, row)
		}
		out[table], _ = json.Marshal(deduped)
	}
	for _, table := range []string{"exploration_nodes", "findings"} {
		rows, err := decodeArchiveRows(tables[table])
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			key := "asset_ids"
			container := row
			if table == "exploration_nodes" {
				payload, ok := row["payload"].(map[string]any)
				if !ok {
					continue
				}
				container = payload
			}
			if values, ok := container[key].([]any); ok {
				seenIDs := make(map[int64]bool, len(values))
				deduped := make([]any, 0, len(values))
				for _, value := range values {
					if old, ok := jsonInt64(value); ok {
						if replacement, exists := mapping[old]; exists {
							value = replacement
							old = replacement
						}
						if seenIDs[old] {
							continue
						}
						seenIDs[old] = true
					}
					deduped = append(deduped, value)
				}
				container[key] = deduped
			}
		}
		out[table], _ = json.Marshal(rows)
	}
	return out, nil
}

func restoreTaskRelations(tx *sql.Tx, taskID int64, raw json.RawMessage) ([]string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	for _, row := range rows {
		sourceID, ok := jsonInt64(row["source_task_id"])
		if !ok || !liveTaskExists(tx, sourceID) {
			warnings = append(warnings, fmt.Sprintf("来源任务 %d 不可用，继承关系已跳过", sourceID))
			continue
		}
		created, _ := row["created_at"].(string)
		if _, err := tx.Exec(`INSERT INTO task_relations(task_id,source_task_id,created_at) VALUES($1,$2,COALESCE($3::timestamptz,now())) ON CONFLICT DO NOTHING`, taskID, sourceID, nilIfEmptyString(created)); err != nil {
			return nil, err
		}
	}
	return warnings, nil
}

func restoreTaskScopes(tx *sql.Tx, raw json.RawMessage) ([]string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	kept := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if companyID, ok := jsonInt64(row["company_id"]); ok && companyID > 0 && !rowExists(tx, "companies", companyID) {
			warnings = append(warnings, fmt.Sprintf("企业 %d 已删除，关联范围已跳过", companyID))
			continue
		}
		kept = append(kept, row)
	}
	if len(kept) == 0 {
		return warnings, nil
	}
	encoded, _ := json.Marshal(kept)
	_, err = tx.Exec(`INSERT INTO task_scope SELECT * FROM json_populate_recordset(NULL::task_scope,$1::json) ON CONFLICT DO NOTHING`, string(encoded))
	return warnings, err
}

func restoreTaskLLMProfiles(tx *sql.Tx, raw json.RawMessage) ([]string, error) {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	position := 0
	for _, row := range rows {
		profileID, ok := jsonInt64(row["profile_id"])
		if !ok || !rowExists(tx, "llm_profiles", profileID) {
			warnings = append(warnings, fmt.Sprintf("LLM 配置 %d 已删除，配置链项已跳过", profileID))
			continue
		}
		taskID, _ := jsonInt64(row["task_id"])
		status, _ := row["status"].(string)
		lastError, _ := row["last_error"].(string)
		exhaustedAt, _ := row["exhausted_at"].(string)
		createdAt, _ := row["created_at"].(string)
		updatedAt, _ := row["updated_at"].(string)
		if _, err := tx.Exec(`INSERT INTO task_llm_profiles(task_id,profile_id,position,status,last_error,exhausted_at,created_at,updated_at)
	VALUES($1,$2,$3,$4,NULLIF($5,''),$6::timestamptz,COALESCE($7::timestamptz,now()),COALESCE($8::timestamptz,now()))
	ON CONFLICT DO NOTHING`, taskID, profileID, position, status, lastError,
			nilIfEmptyString(exhaustedAt), nilIfEmptyString(createdAt), nilIfEmptyString(updatedAt)); err != nil {
			return nil, err
		}
		position++
	}
	return warnings, nil
}

func restoreInterceptRows(tx *sql.Tx, raw json.RawMessage) error {
	rows, err := decodeArchiveRows(raw)
	if err != nil {
		return err
	}
	for _, row := range rows {
		// Archives predating approval snapshots lack this NOT NULL column.
		if source, _ := row["decision_source"].(string); source == "" {
			source = "unknown"
			if row["rule_id"] != nil {
				source = "rule"
			} else if reason, _ := row["reason"].(string); strings.HasPrefix(reason, "[模型]") {
				source = "model"
			}
			row["decision_source"] = source
		}
		if status, _ := row["status"].(string); status == "pending" {
			row["status"] = "timeout"
			row["reason"] = "任务归档期间审批已超时"
			row["decided_at"] = time.Now().UTC()
			if audit, ok := row["audit"].(map[string]any); ok {
				audit["effective_action"] = "deny"
				audit["decision_reason"] = "任务归档期间审批已超时"
				audit["execution_status"] = "not_executed"
			}
		} else if audit, ok := row["audit"].(map[string]any); ok && audit["execution_status"] == "awaiting_result" {
			// An archived run cannot resume its former result callback.
			audit["execution_status"] = "unknown"
		}
	}
	if len(rows) == 0 {
		return nil
	}
	encoded, _ := json.Marshal(rows)
	_, err = tx.Exec(`INSERT INTO intercept_pending SELECT * FROM json_populate_recordset(NULL::intercept_pending,$1::json)`, string(encoded))
	return err
}

func liveTaskExists(tx *sql.Tx, id int64) bool {
	var exists bool
	_ = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM tasks WHERE id=$1 AND deleted_at IS NULL)`, id).Scan(&exists)
	return exists
}

func nilIfEmptyString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

// CompleteTaskArchiveRestore removes compact metadata after every external
// component has been verified and the package has been consumed.
func (d *DB) CompleteTaskArchiveRestore(archiveID int64) error {
	res, err := d.Exec(`DELETE FROM task_archives archive USING tasks task
WHERE archive.id=$1 AND archive.task_id=task.id AND task.deleted_at IS NULL AND task.archived_at IS NULL`, archiveID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrTaskArchiveState
	}
	return nil
}

// DeleteTaskArchiveStub permanently removes the cold task after its package has
// been staged for deletion. Dependency protection is rechecked transactionally.
func (d *DB) DeleteTaskArchiveStub(archiveID int64) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	var taskID, expID int64
	var state string
	if err := tx.QueryRow(`SELECT archive.task_id,task.exploration_id,archive.state
FROM task_archives archive JOIN tasks task ON task.id=archive.task_id
WHERE archive.id=$1 FOR UPDATE OF archive,task`, archiveID).Scan(&taskID, &expID, &state); err != nil {
		return err
	}
	if state != Deleting {
		return ErrTaskArchiveState
	}
	var dependent int64
	err = tx.QueryRow(`SELECT task_id FROM task_archives WHERE id<>$1 AND $2=ANY(source_task_ids) LIMIT 1`, archiveID, taskID).Scan(&dependent)
	if err == nil {
		return fmt.Errorf("%w: task %d", ErrTaskArchiveDeleteBlocked, dependent)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE id=$1 AND archived_at IS NOT NULL`, taskID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM explorations WHERE id=$1`, expID); err != nil {
		return err
	}
	return tx.Commit()
}

// ArchivedAggregateStats returns compact summaries used by global dashboards so
// cold data does not disappear from historical totals.
func (d *DB) ArchivedAggregateStats() ([]json.RawMessage, error) {
	rows, err := d.Query(`SELECT archive.aggregate_stats
FROM task_archives archive
JOIN tasks task ON task.id=archive.task_id
WHERE task.archived_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var raw json.RawMessage
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, rows.Err()
}

// Case metadata is restored after findings, without changing evidence or report
// versions. Historical event finding IDs may name findings deleted before archive.
func restoreFindingCasesTx(tx *sql.Tx, snapshot *TaskArchiveSnapshot) error {
	caseIDs := map[int64]int64{}
	ownedFindings := map[int64]bool{}
	frows, err := tx.Query(`SELECT id FROM findings WHERE task_id=$1`, snapshot.TaskID)
	if err != nil {
		return err
	}
	for frows.Next() {
		var fid int64
		if err := frows.Scan(&fid); err != nil {
			frows.Close()
			return err
		}
		ownedFindings[fid] = true
	}
	if err := frows.Err(); err != nil {
		frows.Close()
		return err
	}
	frows.Close()

	ownedFinding := func(value any) error {
		id, ok := jsonInt64(value)
		if !ok || id <= 0 {
			return errors.New("invalid archived case finding ID")
		}
		if !ownedFindings[id] {
			return fmt.Errorf("case references finding outside archived task: %d", id)
		}
		return nil
	}
	for _, table := range []string{"finding_cases", "finding_case_members", "finding_case_events", "finding_case_suggestions", "finding_case_blocks", "finding_case_review_runs"} {
		rows, err := decodeArchiveRows(snapshot.Tables[table])
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		hasID := table == "finding_cases" || table == "finding_case_events" || table == "finding_case_suggestions"
		var (
			rowIDs        []int64
			existingIDs   map[int64]bool
			remapEvents   bool
			maxSnapshotID int64
		)
		if hasID {
			rowIDs = make([]int64, len(rows))
			seenIDs := make(map[int64]bool, len(rows))
			for i, row := range rows {
				if row == nil {
					return errors.New("archived case row must be an object")
				}
				old, ok := jsonInt64(row["id"])
				if !ok || old <= 0 || seenIDs[old] {
					if table == "finding_case_events" && !ok {
						return errors.New("invalid archived case event ID")
					}
					return errors.New("invalid or duplicate archived case row ID")
				}
				seenIDs[old] = true
				rowIDs[i] = old
				if old > maxSnapshotID {
					maxSnapshotID = old
				}
			}
			existingIDs, err = queryExistingIDs(tx, table, rowIDs)
			if err != nil {
				return err
			}
			if table == "finding_case_events" {
				// History is displayed in ID order. If one ID is occupied, remap the
				// entire ordered event stream so its relative chronology stays intact.
				remapEvents = len(existingIDs) > 0
			}
			needAlloc := 0
			for _, old := range rowIDs {
				if existingIDs[old] || remapEvents {
					needAlloc++
				}
			}
			var alloc []int64
			if needAlloc > 0 {
				if err := advanceTableSequence(tx, table, maxSnapshotID); err != nil {
					return err
				}
				alloc, err = allocateSequenceIDs(tx, table, needAlloc)
				if err != nil {
					return err
				}
			}
			allocIdx := 0
			for i, row := range rows {
				old := rowIDs[i]
				candidate := old
				if existingIDs[old] || remapEvents {
					candidate = alloc[allocIdx]
					allocIdx++
				}
				row["id"] = candidate
				if table == "finding_cases" {
					caseIDs[old] = candidate
				}
			}
		}
		for _, row := range rows {
			if row == nil {
				return errors.New("archived case row must be an object")
			}
			if table == "finding_cases" || table == "finding_case_suggestions" || table == "finding_case_review_runs" {
				if id, ok := jsonInt64(row["task_id"]); !ok || id != snapshot.TaskID {
					return errors.New("archived case task mismatch")
				}
			}
			if table == "finding_case_members" || table == "finding_case_events" {
				old, ok := jsonInt64(row["case_id"])
				replacement, exists := caseIDs[old]
				if !ok || !exists {
					return errors.New("archived case reference is missing")
				}
				row["case_id"] = replacement
			}
			if table == "finding_case_members" {
				if err := ownedFinding(row["finding_id"]); err != nil {
					return err
				}
			}
			if table == "finding_case_suggestions" || table == "finding_case_blocks" {
				for _, key := range []string{"left_id", "right_id"} {
					if err := ownedFinding(row[key]); err != nil {
						return err
					}
				}
			}
			if table == "finding_case_review_runs" {
				// Archives from before completion tracking have no acceptance fields.
				if row["reviewed_ids"] == nil {
					row["reviewed_ids"] = []int64{}
				}
				if row["conclusion"] == nil {
					row["conclusion"] = map[string]any{}
				}
			}
		}
		encoded, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO `+table+` SELECT * FROM json_populate_recordset(NULL::`+table+`,$1::json)`, string(encoded)); err != nil {
			return err
		}
		if hasID {
			if err := advanceTableSequence(tx, table, 1); err != nil {
				return err
			}
		}
	}
	return nil
}

// Legacy cross-task group references must not be silently detached by compaction.
func validateTaskCaseOwnership(tx *sql.Tx, taskID int64) error {
	var invalid bool
	err := tx.QueryRow(`SELECT EXISTS(
 SELECT 1 FROM finding_case_members m JOIN finding_cases c ON c.id=m.case_id JOIN findings f ON f.id=m.finding_id
 WHERE (c.task_id=$1 OR f.task_id=$1) AND c.task_id IS DISTINCT FROM f.task_id
 UNION ALL
 SELECT 1 FROM finding_case_suggestions s JOIN findings l ON l.id=s.left_id JOIN findings r ON r.id=s.right_id
 WHERE (s.task_id=$1 OR l.task_id=$1 OR r.task_id=$1) AND (s.task_id IS DISTINCT FROM l.task_id OR s.task_id IS DISTINCT FROM r.task_id)
 UNION ALL
 SELECT 1 FROM finding_case_blocks b JOIN findings l ON l.id=b.left_id JOIN findings r ON r.id=b.right_id
 WHERE (l.task_id=$1 OR r.task_id=$1) AND l.task_id IS DISTINCT FROM r.task_id
 )`, taskID).Scan(&invalid)
	if err != nil {
		return err
	}
	if invalid {
		return errors.New("case metadata references findings outside archived task")
	}
	return nil
}
