// Package noaadapter wires the pure noa engine into Norma: it projects
// llm.Message into noa's flat representation and back, persists state and
// archives, and exposes the Compress tool.
//
// See docs/noa-实施方案.md for the specification.
package noaadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"sync"

	"github.com/Autumn-27/norma/noa"
)

type sha256Scratch struct {
	h   hash.Hash
	buf [4096]byte
}

var sha256ScratchPool = sync.Pool{
	New: func() any { return &sha256Scratch{h: sha256.New()} },
}

func (s *sha256Scratch) writeString(str string) {
	for len(str) > 0 {
		n := copy(s.buf[:], str)
		_, _ = s.h.Write(s.buf[:n])
		str = str[n:]
	}
}

// DeriveMessageID computes a message's stable identity.
//
// llm.Message has no id field, so noa derives one from the content. A content
// hash rather than an array index is not a stylistic choice: indices shift
// whenever a message is pruned, a nudge is injected, or a session resumes, and
// every ref in the map would break at once. A hash stays put.
//
// text must already have any ref tag stripped. A tag inside the hash would make
// the id change every time the tag is re-rendered, which is every turn.
func DeriveMessageID(role noa.Role, ct noa.ContentType, text, toolCallID, toolName string) string {
	sc := sha256ScratchPool.Get().(*sha256Scratch)
	sc.h.Reset()
	sc.writeString(string(role))
	sc.writeString("|")
	sc.writeString(string(ct))
	sc.writeString("|")
	sc.writeString(toolCallID)
	sc.writeString("|")
	sc.writeString(toolName)
	sc.writeString("|")
	sc.writeString(text)
	var sum [sha256.Size]byte
	sc.h.Sum(sum[:0])
	sha256ScratchPool.Put(sc)
	var out [2 + 16]byte
	out[0], out[1] = 'h', '_'
	hex.Encode(out[2:], sum[:8])
	return string(out[:])
}

// ClusterCounter disambiguates messages that hash identically.
//
// Repeating a command produces byte-identical output, and two messages sharing
// an id would collapse into one in the ref map. The counter appends an
// occurrence suffix so each keeps its own identity, while the first occurrence
// keeps the bare hash — so an unchanged history projects to unchanged ids.
type ClusterCounter struct {
	counts map[string]int
}

// NewClusterCounter returns a counter for one projection pass. It must be fresh
// per pass: reusing one across passes would give the same message a different
// suffix each time.
func NewClusterCounter() *ClusterCounter {
	return &ClusterCounter{counts: map[string]int{}}
}

// Next returns the id to use for the next occurrence of base.
func (c *ClusterCounter) Next(base string) string {
	n := c.counts[base]
	c.counts[base] = n + 1
	if n == 0 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, n)
}
