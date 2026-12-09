package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// A finding has two identities: the standalone findings record (finding_id)
// and its exploration node (finding_node_id). Historically each evidence tool
// accepted only one of them, and the prompts carried a long "which number goes
// where" band-aid. FindingRef resolution makes the distinction a Go concern:
// the finding tools accept either identity and the wrapper hands every
// underlying handler the exact one it expects.

// FindingRef is the canonical pair of identities of one finding.
type FindingRef struct {
	RecordID int64 `json:"finding_id"`
	NodeID   int64 `json:"finding_node_id"`
}

// findingRefLister enumerates the findings visible to one exploration.
type findingRefLister func(ctx context.Context) ([]FindingRef, error)

type findingRefStoreKey struct{}

// WithFindingRefStore attaches the exploration whose findings the finding
// tools may resolve. Task agents attach their own store; hosts running other
// sessions in a task context (e.g. the reporter) can attach it too.
func WithFindingRefStore(ctx context.Context, ts *db.ExplorationStore) context.Context {
	if ts == nil {
		return ctx
	}
	return context.WithValue(ctx, findingRefStoreKey{}, findingRefLister(func(ctx context.Context) ([]FindingRef, error) {
		return explorationFindingRefs(ctx, ts)
	}))
}

func findingRefResolverFrom(ctx context.Context) findingRefLister {
	if ctx == nil {
		return nil
	}
	lister, _ := ctx.Value(findingRefStoreKey{}).(findingRefLister)
	return lister
}

func explorationFindingRefs(ctx context.Context, ts *db.ExplorationStore) ([]FindingRef, error) {
	nodes, err := ts.ReportFindings(ctx)
	if err != nil {
		return nil, err
	}
	if err := ts.PopulateFindingTrafficIDs(nodes); err != nil {
		return nil, err
	}
	refs := make([]FindingRef, 0, len(nodes))
	for _, n := range nodes {
		if n != nil && n.FindingID > 0 {
			refs = append(refs, FindingRef{RecordID: n.FindingID, NodeID: n.ID})
		}
	}
	return refs, nil
}

// errFindingRefAmbiguous: the number names one finding's record and a
// different finding's node. Guessing would act on the wrong finding.
var errFindingRefAmbiguous = fmt.Errorf("finding 编号有歧义")

// resolveFindingRef maps either identity to the canonical pair. ok=false means
// the id is not a finding of this exploration; callers then pass the input
// through unchanged so the underlying handler reports its own error.
func resolveFindingRef(refs []FindingRef, id int64) (FindingRef, bool, error) {
	if id <= 0 {
		return FindingRef{}, false, nil
	}
	var byNode, byRecord *FindingRef
	for i := range refs {
		if refs[i].NodeID == id {
			byNode = &refs[i]
		}
		if refs[i].RecordID == id {
			byRecord = &refs[i]
		}
	}
	switch {
	case byNode != nil && byRecord != nil && *byNode != *byRecord:
		return FindingRef{}, false, fmt.Errorf("%w：%d 既是漏洞记录 #%d 的记录 ID，又是漏洞节点 #%d 的节点 ID；请改用 finding_node_id=%d 或 finding_node_id=%d 明确指定",
			errFindingRefAmbiguous, id, byRecord.RecordID, byNode.NodeID, byRecord.NodeID, byNode.NodeID)
	case byNode != nil:
		return *byNode, true, nil
	case byRecord != nil:
		return *byRecord, true, nil
	}
	return FindingRef{}, false, nil
}

// findingIDWant says which identity a finding tool's handler reads from its
// finding_id parameter.
type findingIDWant int

const (
	wantRecordID findingIDWant = iota + 1
	wantNodeID
)

// findingRefTools lists the tools whose finding_id parameter is resolved.
// update_finding_report historically reads the node id; the evidence tools
// read the record id.
var findingRefTools = map[string]findingIDWant{
	"get_finding_traffic":   wantRecordID,
	"bind_finding_traffic":  wantRecordID,
	"update_finding_report": wantNodeID,
}

const findingRefParamDesc = "漏洞 ID：独立漏洞记录 ID 或探索节点 ID 均可，系统自动解析"

// withFindingRefResolution wraps the finding tools so their finding_id accepts
// either identity (plus an explicit finding_node_id). Without a resolver the
// tools are returned untouched.
func withFindingRefResolution(tools []actool.CoreTool, resolve findingRefLister) []actool.CoreTool {
	if resolve == nil {
		return tools
	}
	for i, tool := range tools {
		want, ok := findingRefTools[tool.Name()]
		if !ok {
			continue
		}
		tools[i] = &findingRefTool{CoreTool: DecorateTool(tool, tool.Description(), findingRefSchema(tool.InputSchema())), want: want, resolve: resolve}
	}
	return tools
}

// findingRefSchema copies the schema, documents the unified finding_id and
// adds the optional explicit finding_node_id.
func findingRefSchema(schema map[string]any) map[string]any {
	raw, _ := json.Marshal(schema)
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return schema
	}
	props, _ := out["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		out["properties"] = props
	}
	if fid, ok := props["finding_id"].(map[string]any); ok {
		fid["description"] = findingRefParamDesc
		delete(fid, "type") // number or numeric string are both accepted
	} else {
		props["finding_id"] = map[string]any{"description": findingRefParamDesc}
	}
	if _, ok := props["finding_node_id"]; !ok {
		props["finding_node_id"] = map[string]any{"description": "可选：明确指定探索节点 ID（与 finding_id 二选一）"}
	}
	return out
}

type findingRefTool struct {
	actool.CoreTool
	want    findingIDWant
	resolve findingRefLister
}

func (f *findingRefTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	rewritten, err := f.rewrite(ctx, in)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return f.CoreTool.Call(ctx, rewritten, tc)
}

// rewrite resolves finding_id / finding_node_id to the identity the handler
// expects. Inputs that target another task (explicit task_id) or that do not
// name a finding of this exploration pass through unchanged.
func (f *findingRefTool) rewrite(ctx context.Context, in json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(in, &fields); err != nil || fields == nil {
		return in, nil
	}
	if raw, ok := fields["task_id"]; ok {
		if tid := pid(raw); tid > 0 && tid != RunInfoFrom(ctx).TaskID {
			return in, nil
		}
	}
	nodeRaw, hasNode := fields["finding_node_id"]
	delete(fields, "finding_node_id")
	refs, err := f.resolve(ctx)
	if err != nil {
		return nil, fmt.Errorf("解析漏洞编号失败：%v", err)
	}
	var ref FindingRef
	var found bool
	if hasNode && pid(nodeRaw) > 0 {
		nodeID := pid(nodeRaw)
		for _, r := range refs {
			if r.NodeID == nodeID {
				ref, found = r, true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("finding_node_id=%d 不是本任务的漏洞节点", nodeID)
		}
	} else {
		ref, found, err = resolveFindingRef(refs, pid(fields["finding_id"]))
		if err != nil {
			return nil, err
		}
	}
	if !found {
		return in, nil
	}
	canonical := ref.RecordID
	if f.want == wantNodeID {
		canonical = ref.NodeID
	}
	if isJSONString(fields["finding_id"]) {
		fields["finding_id"], _ = json.Marshal(strconv.FormatInt(canonical, 10))
	} else {
		fields["finding_id"], _ = json.Marshal(canonical)
	}
	return json.Marshal(fields)
}

func isJSONString(raw json.RawMessage) bool {
	return strings.HasPrefix(strings.TrimSpace(string(raw)), `"`)
}
