package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	actool "github.com/Autumn-27/norma/tool"
)

func (s *Server) listActiveFindingRetests(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	items, err := pg.ListActiveFindingRetests(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"retests": items})
}

func (s *Server) listFindingRetests(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	f, err := pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	items, err := pg.ListFindingRetests(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"retests": items})
}

func (s *Server) startFindingRetest(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	var req struct {
		Notes string `json:"notes"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	req.Notes = strings.TrimSpace(req.Notes)
	if utf8.RuneCountInString(req.Notes) > 4000 {
		writeErr(w, 400, "复测补充说明最多 4000 个字符")
		return
	}
	f, err := pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	a, err := pg.GetAgentByKey(db.FindingRetestAgentKey)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if a == nil || !a.Enabled {
		writeErr(w, 409, "漏洞复测 Agent 不存在或未启用，请在 Agent 管理中配置 retester")
		return
	}
	for _, key := range []string{"get_finding_retest_context", "record_finding_retest_result"} {
		t, err := pg.GetTool(key)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if t == nil || !t.Enabled || !slices.Contains(t.Agents, a.Key) {
			writeErr(w, 409, "请为复测 Agent 启用并绑定工具："+key)
			return
		}
	}
	if s.resolveChatAgent(&db.Conversation{AgentKey: a.Key}) == nil {
		writePublicErr(w, 503, s.chatUnavailableReason())
		return
	}
	if s.lifecycleCtx().Err() != nil {
		writePublicErr(w, 503, "服务正在停止")
		return
	}
	retest, conv, created, err := pg.CreateFindingRetest(r.Context(), id, req.Notes)
	if errors.Is(err, db.ErrTaskArchiveState) {
		writeErr(w, http.StatusConflict, "任务正在归档或已归档，当前不能发起复测")
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "finding not found")
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if created {
		busyKey := s.convBusyKey(conv.ID)
		s.chatMu.Lock()
		s.chatBusy[busyKey] = true
		s.chatMu.Unlock()
		s.runConversation(conv, retest.InitialMessage(), busyKey)
	}
	code := http.StatusOK
	if created {
		code = http.StatusAccepted
	}
	writeJSON(w, code, map[string]any{"retest": retest, "created": created})
}

// Both tools derive the finding from server-owned conversation context. Tool
// arguments cannot redirect a result into a different finding or conversation.
func (s *Server) findingRetestTools() []actool.CoreTool {
	return []actool.CoreTool{
		roTool("get_finding_retest_context", "读取当前复测会话关联的漏洞证据快照、复测状态、补充说明与当前任务约束。无参数，只能读取本会话。",
			objSchema(map[string]any{}), func(ctx context.Context, _ json.RawMessage) (actool.Result, error) {
				r, err := s.m.pg.FindingRetestForConversation(ctx, intercept.ConvIDFromContext(ctx))
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if r == nil {
					return actool.Errorf("当前会话未关联复测记录，请从漏洞详情发起复测"), nil
				}
				var constraints []db.Constraint
				f, err := s.m.pg.GetFinding(r.FindingID)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if f != nil && f.TaskID != nil {
					if task, ok := s.m.Task(strconv.FormatInt(*f.TaskID, 10)); ok {
						constraints, err = task.Store.ListConstraints()
						if err != nil {
							return actool.Errorf(err.Error()), nil
						}
					}
				}
				// The recorded proof traffic (when the finding carries any) gives the
				// retester the exact bound proof request(s) and response metadata so it
				// can replay real bytes rather than reconstructing from prose.
				return jsonResult(map[string]any{
					"retest":              r,
					"current_constraints": constraints,
					"proof_traffic":       s.retestProofTraffic(ctx, r.FindingID),
				})
			}),
		wrTool("record_finding_retest_result", "为当前复测会话保存唯一结论；原漏洞证据与报告保持不变。会话成功结束且结论为 fixed 时，系统自动将漏洞状态改为已修复；其他结论保留原状态。必须提供本次实际检查的证据，无法确认时写明阻塞原因。reproduced / fixed 结论建议同时填写 negative_control 记录等价正常对照请求/命令与输出。",
			objSchema(map[string]any{
				"verdict":          map[string]any{"type": "string", "enum": []string{"reproduced", "fixed", "inconclusive"}},
				"summary":          strParam("本次复测结论摘要"),
				"evidence":         strParam("Markdown：本次实际步骤、观察、对照、结论依据；无法确认则列出已检查内容和阻塞原因"),
				"negative_control": strParam("可选（reproduced/fixed 建议提供）：等价正常/良性对照请求或命令及其实际输出，用于区分真实漏洞与通用错误或静态响应（最多 4000 字符）"),
			}, "verdict", "summary", "evidence"), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				var a struct {
					Verdict         string `json:"verdict"`
					Summary         string `json:"summary"`
					Evidence        string `json:"evidence"`
					NegativeControl string `json:"negative_control"`
				}
				if err := json.Unmarshal(in, &a); err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if strings.TrimSpace(a.Evidence) == "" {
					return actool.Errorf("evidence is required"), nil
				}
				neg := strings.TrimSpace(a.NegativeControl)
				if len([]rune(neg)) > 4000 {
					return actool.Errorf("negative_control exceeds maximum length of 4000 characters"), nil
				}
				evidence := a.Evidence
				if neg != "" {
					evidence = strings.TrimRight(evidence, "\r\n") + "\n\n### Equivalent negative control\n" + neg
				}
				if err := s.m.pg.RecordFindingRetestResult(ctx, intercept.ConvIDFromContext(ctx), a.Verdict, a.Summary, evidence); err != nil {
					return actool.Errorf(err.Error()), nil
				}
				return jsonResult(map[string]any{
					"saved":                     true,
					"verdict":                   a.Verdict,
					"negative_control_recorded": neg != "",
				})
			}),
	}
}

// Seed the editable agent atomically, without an automatic discovery trigger.
// Once seeded, user edits/deletion survive restarts; a pre-existing key is kept.
func (s *Server) seedFindingRetester() error {
	for _, t := range s.findingRetestTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings, _ := json.Marshal([]string{db.FindingRetestAgentKey})
		if err := s.m.pg.SeedTool(t.Name(), t.Description(), schema, bindings); err != nil {
			return err
		}
		if t.Name() == "record_finding_retest_result" {
			s.upgradeFindingRetestResultSchema(schema)
		}
	}
	return s.m.pg.SeedFindingRetesterAgent(context.Background(), agent.RetesterDefaultPrompt)
}

// upgradeFindingRetestResultSchema adds optional properties introduced after
// initial seeding (such as negative_control) to existing databases without
// overwriting operator customizations.
func (s *Server) upgradeFindingRetestResultSchema(raw []byte) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	var properties map[string]json.RawMessage
	if err := json.Unmarshal(obj["properties"], &properties); err != nil {
		return
	}
	prop := properties["negative_control"]
	if len(prop) == 0 {
		return
	}
	if err := s.m.pg.UpgradeToolPropertySchema("record_finding_retest_result", "negative_control", prop); err != nil {
		log.Printf("[retest] upgrade record_finding_retest_result.negative_control: %v", err)
	}
}

func (s *Server) finishRetest(id int64, status, reason string) {
	if err := s.m.pg.FinishFindingRetest(id, status, reason); err != nil {
		// Surface failure to the conversation runner rather than inventing a result.
		log.Printf("[retest %d] finish: %v", id, err)
	}
}

const (
	retestCtxMaxBindings = 12
	retestCtxMaxReqBody  = 32 << 10
	retestCtxMaxRespHead = 2 << 10
)

func (s *Server) retestProofTraffic(ctx context.Context, findingID int64) []map[string]any {
	ft, err := s.m.pg.GetFindingTraffic(ctx, findingID)
	if err != nil || ft == nil || len(ft.Bindings) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(ft.Bindings))
	for i, b := range ft.Bindings {
		if i >= retestCtxMaxBindings {
			break
		}
		snap := b.Snapshot
		resp := map[string]any{"status": snap.Status, "length": snap.RespLen}
		if snap.ContentType != "" {
			resp["content_type"] = snap.ContentType
		}
		if head := truncateForContext(snap.RespHead, retestCtxMaxRespHead); head != "" {
			resp["headers"] = head
		}
		item := map[string]any{
			"role":              b.Role,
			"method":            snap.Method,
			"url":               snap.URL,
			"request_headers":   snap.ReqHead,
			"request_body_len":  snap.ReqLen,
			"recorded_response": resp,
		}
		if b.Note != "" {
			item["note"] = b.Note
		}
		if snap.ReqLen > 0 {
			if body, truncated, binary := s.openRetestReqBody(snap); binary {
				item["request_body"] = fmt.Sprintf("(binary body, %d bytes — load from evidence if needed)", snap.ReqLen)
			} else if body != "" {
				item["request_body"] = body
				if truncated {
					item["request_body_truncated"] = true
				}
			}
		}
		out = append(out, item)
	}
	return out
}

func (s *Server) openRetestReqBody(snap db.TrafficEvidenceSnapshot) (body string, truncated, binary bool) {
	f, _, err := s.evidenceStore().OpenBody(snap, "request")
	if err != nil {
		return "", false, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, retestCtxMaxReqBody+1))
	if err != nil || len(raw) == 0 {
		return "", false, false
	}
	if len(raw) > retestCtxMaxReqBody {
		raw = raw[:retestCtxMaxReqBody]
		truncated = true
	}
	if !utf8.Valid(raw) {
		return "", false, true
	}
	return string(raw), truncated, false
}

func truncateForContext(s string, max int) string {
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n…(truncated)"
}
