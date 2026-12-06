package db

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAssetDSLUTF8TokensWithWhitespaceLikeContinuationBytes(t *testing.T) {
	// Multi-byte UTF-8 runes whose trailing bytes equal 0x85 (NEL) or 0xA0 (NBSP):
	// "加" = E5 8A A0, "速" = E9 80 9F, "入" = E5 85 A5, "ホ" = E3 83 A0, "だ" = E3 81 A0
	cases := []struct {
		dsl       string
		wantField string
		wantValue string
	}{
		{`domain=加速.example.com`, "domain", "加速.example.com"},
		{`url=/入口/ホーム`, "url", "/入口/ホーム"},
		{`title=ただいま`, "title", "ただいま"},
		{`url="https://example.com/加速 入口"`, "url", "https://example.com/加速 入口"},
		{`"AND"`, "", "AND"},
		{`"OR"`, "", "OR"},
	}
	for _, tc := range cases {
		if err := ValidateDSL(tc.dsl); err != nil {
			t.Errorf("ValidateDSL(%q) unexpected error: %v", tc.dsl, err)
		}
		node, err := ParseDSL(tc.dsl)
		if err != nil {
			t.Errorf("ParseDSL(%q) unexpected error: %v", tc.dsl, err)
			continue
		}
		if node == nil || node.expr == nil {
			t.Errorf("ParseDSL(%q) expected leaf Expr, got %+v", tc.dsl, node)
			continue
		}
		if node.expr.Field != tc.wantField || node.expr.Value != tc.wantValue {
			t.Errorf("ParseDSL(%q) = (%q, %q), want (%q, %q)", tc.dsl, node.expr.Field, node.expr.Value, tc.wantField, tc.wantValue)
		}
	}
}

func TestAssetDSLUTF8DeterministicFuzz(t *testing.T) {
	runes := []rune{'加', '速', '入', '口', 'ホ', 'ー', 'ム', 'だ', 'あ', 'a', '1', '-', '_', '/', '.'}
	for i := 0; i < 64; i++ {
		var b strings.Builder
		for j := 0; j < 6; j++ {
			b.WriteRune(runes[(i*7+j*3)%len(runes)])
		}
		tok := b.String()
		if !utf8.ValidString(tok) {
			t.Fatalf("generated invalid utf8: %x", tok)
		}
		expr := fmt.Sprintf("domain=%s OR title=\"%s\"", tok, tok)
		if err := ValidateDSL(expr); err != nil {
			t.Fatalf("ValidateDSL(%q) failed: %v", expr, err)
		}
		node, err := ParseDSL(expr)
		if err != nil || node == nil || len(node.children) != 2 || node.children[0].expr == nil || node.children[1].expr == nil {
			t.Fatalf("ParseDSL(%q) = %+v, %v", expr, node, err)
		}
		if node.children[0].expr.Value != tok || node.children[1].expr.Value != tok {
			t.Fatalf("ParseDSL(%q) corrupted UTF-8 token: left=%q right=%q want=%q", expr, node.children[0].expr.Value, node.children[1].expr.Value, tok)
		}
	}
}

func TestAssetDSLQuotesEscapesOperatorsAndMaxLeaves(t *testing.T) {
	node, err := ParseDSL(`title="hello \"world\" \\ test"`)
	if err != nil {
		t.Fatalf("escaped quote DSL failed: %v", err)
	}
	if node.expr.Value != `hello "world" \ test` {
		t.Fatalf("escaped quote value = %q", node.expr.Value)
	}
	if err := ValidateDSL(`title="unclosed`); err == nil {
		t.Fatal("expected error for unclosed quote")
	}
	if err := ValidateDSL(`title="AND" AND domain="OR"`); err != nil {
		t.Fatalf("quoted AND/OR value failed: %v", err)
	}

	var parts []string
	for i := 0; i <= dslMaxLeaves; i++ {
		parts = append(parts, fmt.Sprintf("domain=h%d.example.com", i))
	}
	overLimit := strings.Join(parts, " OR ")
	if err := ValidateDSL(overLimit); err == nil {
		t.Fatalf("expected error when exceeding dslMaxLeaves (%d)", dslMaxLeaves)
	}
}
