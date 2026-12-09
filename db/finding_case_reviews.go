package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

var ErrFindingCaseReviewBusy = errors.New("该任务已有排队或运行中的漏洞整理，请等待完成或停止后重试")

type FindingCaseReviewReservation struct {
	TaskID         int64
	ConversationID int64
	FindingIDs     []int64
}

// Reserve all source tasks atomically, so a concurrent click cannot start a
// second review and a mixed-task request cannot partially enqueue its work.
func (d *DB) CreateFindingCaseReviews(ctx context.Context, batches map[int64][]int64) ([]FindingCaseReviewReservation, error) {
	tasks := make([]int64, 0, len(batches))
	for task := range batches {
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i] < tasks[j] })
	out := []FindingCaseReviewReservation{}
	err := d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		for _, task := range tasks {
			if err := lockCaseTask(tx, task); err != nil {
				return err
			}
			var busy bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_case_review_runs WHERE task_id=$1 AND state IN ('queued','running'))`, task).Scan(&busy); err != nil {
				return err
			}
			if busy {
				return fmt.Errorf("%w（任务 #%d）", ErrFindingCaseReviewBusy, task)
			}
		}
		for _, task := range tasks {
			ids := []int64{}
			seen := map[int64]bool{}
			for _, id := range batches[task] {
				if seen[id] {
					continue
				}
				seen[id] = true
				var source int64
				if err := tx.QueryRow(`SELECT task_id FROM findings WHERE id=$1`, id).Scan(&source); err != nil {
					return err
				}
				if source != task {
					return errors.New("所选漏洞不属于来源任务")
				}
				ids = append(ids, id)
			}
			if len(ids) == 0 {
				return errors.New("请选择原始上报")
			}
			raw, err := json.Marshal(ids)
			if err != nil {
				return err
			}
			var conv int64
			if err := tx.QueryRow(`INSERT INTO conversations(agent_key,title) VALUES('reporter',$1) RETURNING id`, fmt.Sprintf("漏洞整理 · task#%d", task)).Scan(&conv); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO finding_case_review_runs(conversation_id,task_id,finding_ids) VALUES($1,$2,$3)`, conv, task, string(raw)); err != nil {
				return err
			}
			out = append(out, FindingCaseReviewReservation{TaskID: task, ConversationID: conv, FindingIDs: ids})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// FindingReviewDecision records one finding's root-cause verdict during a
// historical finding-case review conversation.
type FindingReviewDecision struct {
	FindingID         int64  `json:"finding_id"`
	Verdict           string `json:"verdict"`
	Reason            string `json:"reason"`
	RootCauseEvidence string `json:"root_cause_evidence"`
}

// FindingReviewConclusion is the structured review acceptance payload saved on
// finding_case_review_runs.conclusion.
type FindingReviewConclusion struct {
	Summary   string                  `json:"summary"`
	Decisions []FindingReviewDecision `json:"decisions"`
}

// FindingCaseReviewRun summarizes one row of finding_case_review_runs.
type FindingCaseReviewRun struct {
	ConversationID int64
	TaskID         sql.NullInt64
	State          string
	Error          string
}

func (d *DB) IsHistoricalFindingReview(ctx context.Context, convID int64) (bool, error) {
	var exists bool
	err := d.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM finding_case_review_runs WHERE conversation_id=$1)`, convID).Scan(&exists)
	return exists, err
}

func (d *DB) SetFindingCaseReviewRunState(ctx context.Context, convID int64, state, errMsg string) error {
	if errMsg == "" && state == "running" {
		_, err := d.ExecContext(ctx, `UPDATE finding_case_review_runs SET state='running' WHERE conversation_id=$1`, convID)
		return err
	}
	_, err := d.ExecContext(ctx, `UPDATE finding_case_review_runs SET state=$2,error=$3 WHERE conversation_id=$1`, convID, state, errMsg)
	return err
}

func (d *DB) FinishRunningFindingCaseReviewRun(ctx context.Context, convID int64, state, errMsg string) error {
	_, err := d.ExecContext(ctx, `UPDATE finding_case_review_runs SET state=$2,error=$3 WHERE conversation_id=$1 AND state='running'`, convID, state, errMsg)
	return err
}

func (d *DB) MarkFindingCaseReviewFindingReviewed(ctx context.Context, convID, findingID int64) error {
	_, err := d.ExecContext(ctx, `UPDATE finding_case_review_runs SET reviewed_ids=CASE WHEN reviewed_ids @> jsonb_build_array($2::bigint) THEN reviewed_ids ELSE reviewed_ids || jsonb_build_array($2::bigint) END WHERE conversation_id=$1 AND finding_ids @> jsonb_build_array($2::bigint)`, convID, findingID)
	return err
}

func (d *DB) FailInterruptedFindingCaseReviewRuns(ctx context.Context, reason string) error {
	_, err := d.ExecContext(ctx, `UPDATE finding_case_review_runs SET state='failed',error=$1 WHERE state IN ('queued','running')`, reason)
	return err
}

func (d *DB) ListFindingCaseReviewRuns(ctx context.Context, limit int) ([]FindingCaseReviewRun, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := d.QueryContext(ctx, `SELECT conversation_id,task_id,state,error FROM finding_case_review_runs ORDER BY conversation_id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []FindingCaseReviewRun{}
	for rows.Next() {
		var run FindingCaseReviewRun
		if err := rows.Scan(&run.ConversationID, &run.TaskID, &run.State, &run.Error); err != nil {
			return nil, err
		}
		items = append(items, run)
	}
	return items, rows.Err()
}

func (d *DB) FindingCaseReviewSelection(ctx context.Context, convID int64) ([]int64, bool, error) {
	var raw json.RawMessage
	err := d.QueryRowContext(ctx, `SELECT finding_ids FROM finding_case_review_runs WHERE conversation_id=$1`, convID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	ids := []int64{}
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, false, err
	}
	return ids, true, nil
}

func (d *DB) FindingCaseReviewScopeState(ctx context.Context, convID int64) ([]int64, json.RawMessage, bool, error) {
	var raw, conclusion json.RawMessage
	err := d.QueryRowContext(ctx, `SELECT finding_ids,conclusion FROM finding_case_review_runs WHERE conversation_id=$1`, convID).Scan(&raw, &conclusion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, nil, false, err
	}
	return ids, conclusion, true, nil
}

func (d *DB) FindingCaseReviewConclusion(ctx context.Context, convID int64) (json.RawMessage, error) {
	var raw json.RawMessage
	err := d.QueryRowContext(ctx, `SELECT conclusion FROM finding_case_review_runs WHERE conversation_id=$1`, convID).Scan(&raw)
	return raw, err
}

func (d *DB) FindingCaseSuggestionTaskID(ctx context.Context, suggestionID int64) (int64, error) {
	var taskID int64
	err := d.QueryRowContext(ctx, `SELECT task_id FROM finding_case_suggestions WHERE id=$1`, suggestionID).Scan(&taskID)
	return taskID, err
}

// SaveFindingCaseReviewConclusion atomically validates every selected finding's
// review verdict, checks case report freshness/completeness, and persists the
// review conclusion inside the evidence transaction boundary.
func (d *DB) SaveFindingCaseReviewConclusion(ctx context.Context, convID int64, a FindingReviewConclusion, validateReport func(string) error) error {
	if convID <= 0 {
		return errors.New("仅用于有上下文的历史整理会话")
	}
	return d.WithEvidenceTx(ctx, func(tx *sql.Tx) error {
		var taskID int64
		if err := tx.QueryRowContext(ctx, `SELECT task_id FROM finding_case_review_runs WHERE conversation_id=$1`, convID).Scan(&taskID); err != nil {
			return err
		}
		if err := LockTaskEvidenceTx(tx, taskID); err != nil {
			return err
		}
		var idsRaw, readsRaw json.RawMessage
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT finding_ids,reviewed_ids,state FROM finding_case_review_runs WHERE conversation_id=$1 FOR UPDATE`, convID).Scan(&idsRaw, &readsRaw, &state); err != nil {
			return err
		}
		if state != "running" {
			return errors.New("整理会话未运行，不能提交验收")
		}
		var ids, reads []int64
		if err := json.Unmarshal(idsRaw, &ids); err != nil {
			return err
		}
		if err := json.Unmarshal(readsRaw, &reads); err != nil {
			return err
		}
		read := map[int64]bool{}
		for _, id := range reads {
			read[id] = true
		}
		decisions := map[int64]FindingReviewDecision{}
		for _, dec := range a.Decisions {
			if _, ok := decisions[dec.FindingID]; ok {
				return errors.New("重复的判断编号")
			}
			decisions[dec.FindingID] = dec
		}
		if strings.TrimSpace(a.Summary) == "" || len(ids) != len(decisions) {
			return errors.New("须提供总结和覆盖全部所选记录的逐条判断")
		}
		for _, id := range ids {
			dec, ok := decisions[id]
			if !ok || !read[id] {
				return fmt.Errorf("请先 get_finding_record 读取并判断所选记录 #%d", id)
			}
			if strings.TrimSpace(dec.Reason) == "" || strings.TrimSpace(dec.RootCauseEvidence) == "" {
				return fmt.Errorf("记录 #%d 缺少判断理由或根因证据", id)
			}
			var cid sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT m.case_id FROM findings f LEFT JOIN finding_case_members m ON m.finding_id=f.id WHERE f.id=$1`, id).Scan(&cid); err != nil {
				return err
			}
			switch dec.Verdict {
			case "merged":
				if !cid.Valid {
					return fmt.Errorf("记录 #%d 尚未归并", id)
				}
			case "suggested":
				var pending bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM finding_case_suggestions WHERE state='pending' AND (left_id=$1 OR right_id=$1) AND $2::jsonb @> jsonb_build_array(left_id) AND $2::jsonb @> jsonb_build_array(right_id))`, id, string(idsRaw)).Scan(&pending); err != nil {
					return err
				}
				if !pending {
					return fmt.Errorf("记录 #%d 须先保存待确认建议", id)
				}
			case "independent":
				if cid.Valid {
					return fmt.Errorf("记录 #%d 已在文件夹中，不能声明为独立", id)
				}
			default:
				return errors.New("无效判断类型")
			}
			if cid.Valid {
				var report string
				var version, rv int64
				var active bool
				if err := tx.QueryRowContext(ctx, `SELECT report,version,report_version,active FROM finding_cases WHERE id=$1 FOR SHARE`, cid.Int64).Scan(&report, &version, &rv, &active); err != nil {
					return err
				}
				if !active || rv != version {
					return fmt.Errorf("文件夹 #%d 的统一报告待更新，请重新读取后更新", cid.Int64)
				}
				if validateReport != nil {
					if err := validateReport(report); err != nil {
						return err
					}
				}
			}
		}
		raw, err := json.Marshal(a)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE finding_case_review_runs SET conclusion=$2 WHERE conversation_id=$1`, convID, string(raw))
		return err
	})
}
