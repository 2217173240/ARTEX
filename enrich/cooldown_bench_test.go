package enrich

import "testing"

func BenchmarkEnrichOnCooldownFull(b *testing.B) {
	e := New(nil, nil, 1)
	defer e.Close()
	for i := int64(1); i <= maxCooldownEntries; i++ {
		_ = e.onCooldown(job{kind: jobHTTP, id: i})
	}
	nextID := int64(maxCooldownEntries + 1)
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		_ = e.onCooldown(job{kind: jobHTTP, id: nextID})
		nextID++
	}
}
