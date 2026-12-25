package noa

import "testing"

func parseCompressInput(s string) CompressParseResult {
	return ParseCompressArgs([]byte(s))
}

// The Responses-format translation layer collides with the message `content`
// field: the array arrives as "" and the real payload sits under `item`. Every
// such call used to fail with ParseContentNotList, which cost the turn its only
// compression attempt.
func TestParseCompressArgsAliasedShapes(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"empty content with item object", `{"content":"","item":{"startId":"m00002","endId":"m00096","summary":"s"}}`},
		{"empty content with items array", `{"content":"","items":[{"startId":"m00002","endId":"m00096","summary":"s"}]}`},
		{"content wraps item array", `{"content":{"item":[{"startId":"m00002","endId":"m00096","summary":"s"}]}}`},
		{"no content, ranges at top level", `{"ranges":[{"startId":"m00002","endId":"m00096","summary":"s"}]}`},
		{"no content, items at top level", `{"items":[{"startId":"m00002","endId":"m00096","summary":"s"}]}`},
		{"non-empty invalid content falls back to alias", `{"content":123,"item":[{"startId":"m00002","endId":"m00096","summary":"s"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := parseCompressInput(tc.in)
			if !r.Diagnostics.Ok || len(r.Ranges) != 1 {
				t.Fatalf("parse(%s) = %+v, want 1 range", tc.in, r.Diagnostics)
			}
			if !r.Diagnostics.Aliased {
				t.Fatalf("parse(%s) should be marked Aliased", tc.in)
			}
			g := r.Ranges[0]
			if g.StartRef != "m00002" || g.EndRef != "m00096" || g.Summary != "s" {
				t.Fatalf("range = %+v", g)
			}
		})
	}
}

// An alias must not rescue a call that carries no usable range.
func TestParseCompressArgsAliasWithoutRangesStillFails(t *testing.T) {
	for _, in := range []string{
		`{"content":"","item":{"summary":"no refs"}}`,
		`{"content":"","item":[{"endId":"m00096","summary":"no start"}]}`,
		`{"topic":"auth"}`,
	} {
		r := parseCompressInput(in)
		if r.Diagnostics.Ok || len(r.Ranges) != 0 {
			t.Errorf("parse(%s) = %+v, want no ranges", in, r.Diagnostics)
		}
	}
}

// A single range object under `content` is accepted too, and is not an alias.
func TestParseCompressArgsSingleRangeObjectAsContent(t *testing.T) {
	r := parseCompressInput(`{"content":{"startId":"m00002","endId":"m00096","summary":"s"}}`)
	if !r.Diagnostics.Ok || len(r.Ranges) != 1 {
		t.Fatalf("parse = %+v, want 1 range", r.Diagnostics)
	}
	if r.Diagnostics.Aliased {
		t.Fatalf("content-shaped input must not be marked Aliased")
	}
}
