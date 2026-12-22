package tool

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func refMatchGlob(pattern, path string) bool {
	pattern = filepath.ToSlash(pattern)
	path = filepath.ToSlash(path)
	if !strings.Contains(pattern, "/") {
		if ok, _ := filepath.Match(pattern, filepath.Base(path)); ok {
			return true
		}
	}
	return refGlobSegments(strings.Split(pattern, "/"), strings.Split(path, "/"))
}

func refGlobSegments(pat, name []string) bool {
	if len(pat) == 0 {
		return len(name) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(name); i++ {
			if refGlobSegments(pat[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	if ok, _ := filepath.Match(pat[0], name[0]); !ok {
		return false
	}
	return refGlobSegments(pat[1:], name[1:])
}

func TestGlobEquivalence(t *testing.T) {
	patterns := []string{
		"",
		".",
		"*",
		"*.go",
		"?",
		"[a-z].go",
		"[!a].go",
		"[invalid",
		"**",
		"**/**",
		"**/*.go",
		"**/a",
		"a/**",
		"a/**/b",
		"**/a/**/b/**/c",
		"a/**/b/c",
		"a/*/**/b/*.go",
		"/a/b/c",
		"a/b/",
		"/",
		"//",
		"a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t",
		"a/**/j/**/t",
		"a/**/b/b/c",
	}
	paths := []string{
		"",
		".",
		"/",
		"//",
		"a",
		"a/",
		"/a",
		"a.go",
		"b.go",
		"1.go",
		"dir/a.go",
		"dir/sub/a.go",
		"a/b",
		"a/x/b",
		"a/x/y/b/c",
		"a/b/b/b/c",
		"x/a/y/b/z/c",
		"/a/b/c",
		"a/b/",
		"a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t",
		"a/1/2/3/4/5/6/7/8/9/j/11/12/13/14/15/16/17/18/t",
		"a/1/2/3/4/5/6/7/8/9/j/11/12/13/14/15/16/17/18/u",
		"a/b/c/d/e/f/g/h/i/j/k/l/miss.txt",
	}
	for _, pat := range patterns {
		fn := compileGlob(pat)
		for _, p := range paths {
			got := fn(p)
			want := refMatchGlob(pat, p)
			if got != want {
				t.Fatalf("compileGlob(%q)(%q) = %v, want %v", pat, p, got, want)
			}
			if got2 := matchGlob(pat, p); got2 != want {
				t.Fatalf("matchGlob(%q, %q) = %v, want %v", pat, p, got2, want)
			}
		}
	}
}

func TestGlobMultiDoubleStarLinearNoHang(t *testing.T) {
	// With exponential backtracking this 24-segment miss with 6 "**" hangs.
	pat := "**/a/**/a/**/a/**/a/**/a/**/z/*.go"
	path := strings.Repeat("a/", 24) + "miss.txt"
	start := time.Now()
	if matchGlob(pat, path) {
		t.Fatal("expected non-match")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("glob took too long: %v", elapsed)
	}
}

func BenchmarkGlobSegmentsMultiDoubleStar12(b *testing.B) {
	pat := "**/a/**/a/**/a/**/a/**/z/*.go"
	path := strings.Repeat("a/", 12) + "miss.txt"
	patSegs := strings.Split(pat, "/")
	pathSegs := strings.Split(path, "/")
	compiled := compileGlob(pat)

	b.Run("BeforeRecursive", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if refGlobSegments(patSegs, pathSegs) {
				b.Fatal("unexpected match")
			}
		}
	})
	b.Run("AfterIterative", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if globSegments(patSegs, pathSegs) {
				b.Fatal("unexpected match")
			}
		}
	})
	b.Run("AfterCompiled", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if compiled(path) {
				b.Fatal("unexpected match")
			}
		}
	})
}
