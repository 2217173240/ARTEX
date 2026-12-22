package agent

import "testing"

func TestBlockKeyNoCollision(t *testing.T) {
	a := block{Members: []int64{1, 2, 10}}
	b := block{Members: []int64{1, 5, 10}}
	if blockKey(a) == blockKey(b) {
		t.Fatalf("distinct blocks collided on blockKey=%q", blockKey(a))
	}
	reordered := block{Members: []int64{10, 1, 2}}
	if blockKey(a) != blockKey(reordered) {
		t.Fatalf("same members in different order produced different keys: %q vs %q", blockKey(a), blockKey(reordered))
	}
}
