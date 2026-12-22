package sidequestion

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// SideQuestionService has no harness, tool executor, transcript writer or model
// failover chain. Answer is one completion; Respond adds bounded preparation
// and at most one context-overflow recovery around that completion.
type SideQuestionService struct{ Provider llm.Provider }

type Answer struct {
	Text    string
	Usage   llm.Usage
	ToolUse bool
}

func (s SideQuestionService) Answer(ctx context.Context, req llm.CompletionRequest, streaming bool, update func(Answer)) (out Answer, err error) {
	if streaming {
		complete := false
		var sb strings.Builder
		var lastUpdate time.Time
		const streamUpdateInterval = 50 * time.Millisecond
		for ev, streamErr := range s.Provider.Stream(ctx, req) {
			if streamErr != nil {
				err = streamErr
				break
			}
			isText := false
			switch ev.Type {
			case llm.SETextDelta:
				sb.WriteString(ev.Text)
				isText = true
			case llm.SEToolUseStart:
				out.ToolUse = true
			case llm.SEMessageStart, llm.SEMessageDelta:
				out.Usage.Add(ev.Usage)
			case llm.SEMessageStop:
				complete = true
			}
			if update != nil && (!isText || lastUpdate.IsZero() || time.Since(lastUpdate) >= streamUpdateInterval) {
				out.Text = sb.String()
				lastUpdate = time.Now()
				update(out)
			}
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
		}
		out.Text = sb.String()
		if err == nil && !complete {
			err = errors.New("模型响应中断，请重新提问")
		}
	} else {
		var msg llm.Message
		msg, _, out.Usage, err = s.Provider.Complete(ctx, req)
		out.Text, out.ToolUse = msg.Text(), len(msg.ToolUses()) > 0
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && strings.TrimSpace(out.Text) == "" {
		if out.ToolUse {
			out.Text = "当前旁路提问不能执行工具操作，请在主会话中发出操作请求。"
		} else {
			err = errors.New("模型没有返回回答")
		}
	}
	return out, err
}
