package server

import (
	"regexp"
	"testing"
)

func BenchmarkCompleteTargetMatch(b *testing.B) {
	re := regexp.MustCompile(`([a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)+)(?::([0-9]{1,5}))?`)
	text := "check target app.example.com:8443 now"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, ok := completeTargetMatch(re, text)
		if !ok || len(m) < 3 || m[1] != "app.example.com" || m[2] != "8443" {
			b.Fatalf("unexpected match: %v ok=%v", m, ok)
		}
	}
}
