package noa

import (
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// stripTierSuffix drops a trailing "(tN)" / "(TN)" label as displayed by the
// panel and block map, matching the former \(t\d+\)$ pattern without regex.
func stripTierSuffix(s string) string {
	n := len(s)
	if n < 4 || s[n-1] != ')' {
		return s
	}
	i := n - 2
	for i >= 0 && s[i] >= '0' && s[i] <= '9' {
		i--
	}
	if i == n-2 || i < 1 {
		return s
	}
	if (s[i] == 't' || s[i] == 'T') && s[i-1] == '(' {
		return s[:i-1]
	}
	return s
}

// ParseBlockID accepts "b5", "b005", or a bare "5", plus a trailing tier label
// as displayed ("b5(T2)"). Returns the canonical "bN".
func ParseBlockID(s string) (string, bool) {
	s = stripTierSuffix(strings.TrimSpace(s))
	if len(s) >= 2 && (s[0] == 'b' || s[0] == 'B') {
		i := 1
		for i < len(s) && s[i] == '0' {
			i++
		}
		if i == len(s) || len(s)-i > 9 {
			return "", false
		}
		n := 0
		for ; i < len(s); i++ {
			b := s[i]
			if b < '0' || b > '9' {
				return "", false
			}
			n = n*10 + int(b-'0')
		}
		if n < 1 {
			return "", false
		}
		return "b" + strconv.Itoa(n), true
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 {
		return "b" + strconv.Itoa(n), true
	}
	return "", false
}

// AllocateBlockID hands out the next block id and advances the counter. Block
// ids are a single flat sequence across all tiers: the number therefore encodes
// global creation order, and one counter is one fewer thing to get wrong when
// rebuilding state.
func AllocateBlockID(s *CompressionState) string {
	id := max(s.NextBlockID, 1)
	s.NextBlockID = id + 1
	return fmt.Sprintf("b%d", id)
}

// SummaryMessageID is the synthetic id of a block's rendered summary.
func SummaryMessageID(blockID string) string { return SummaryIDPrefix + blockID }

// BlockIDFromSummaryID is the inverse; ok=false if s is not a summary id.
func BlockIDFromSummaryID(s string) (string, bool) {
	if !strings.HasPrefix(s, SummaryIDPrefix) {
		return "", false
	}
	return strings.TrimPrefix(s, SummaryIDPrefix), true
}

// FindBlock returns a pointer into s.Blocks, or nil.
func FindBlock(s *CompressionState, blockID string) *CompressionBlock {
	for i := range s.Blocks {
		if s.Blocks[i].BlockID == blockID {
			return &s.Blocks[i]
		}
	}
	return nil
}

// ActiveBlocks are the blocks currently standing in for content.
func ActiveBlocks(s CompressionState) []CompressionBlock {
	out := make([]CompressionBlock, 0, len(s.Blocks))
	for _, b := range s.Blocks {
		if b.Active {
			out = append(out, b)
		}
	}
	return out
}

// CoveredMessageIDs is the union of every active block's effective coverage —
// the set prune hides.
func CoveredMessageIDs(s CompressionState) map[string]bool {
	covered := map[string]bool{}
	for _, b := range s.Blocks {
		if !b.Active {
			continue
		}
		for _, id := range b.EffectiveMessageIDs {
			covered[id] = true
		}
	}
	return covered
}

// CloneState deep-copies the state so a pipeline node can mutate freely without
// touching the caller's copy.
func CloneState(s CompressionState) CompressionState {
	out := s
	out.Blocks = make([]CompressionBlock, len(s.Blocks))
	for i, b := range s.Blocks {
		nb := b
		nb.DirectMessageIDs = append([]string(nil), b.DirectMessageIDs...)
		nb.EffectiveMessageIDs = append([]string(nil), b.EffectiveMessageIDs...)
		nb.DirectBlockIDs = append([]string(nil), b.DirectBlockIDs...)
		out.Blocks[i] = nb
	}
	out.MessageRefs = MessageRefMap{
		ByRaw: make(map[string]string, len(s.MessageRefs.ByRaw)),
		ByRef: make(map[string]string, len(s.MessageRefs.ByRef)),
	}
	maps.Copy(out.MessageRefs.ByRaw, s.MessageRefs.ByRaw)
	maps.Copy(out.MessageRefs.ByRef, s.MessageRefs.ByRef)
	out.TokenSnapshot = make(map[string]int, len(s.TokenSnapshot))
	maps.Copy(out.TokenSnapshot, s.TokenSnapshot)
	out.Nudge.LastShownByTier = make(map[Tier]int, len(s.Nudge.LastShownByTier))
	maps.Copy(out.Nudge.LastShownByTier, s.Nudge.LastShownByTier)
	return out
}

// ensureMaps fills in nil maps on a state loaded from disk or built by hand.
func ensureMaps(s *CompressionState) {
	if s.MessageRefs.ByRaw == nil {
		s.MessageRefs.ByRaw = map[string]string{}
	}
	if s.MessageRefs.ByRef == nil {
		s.MessageRefs.ByRef = map[string]string{}
	}
	if s.TokenSnapshot == nil {
		s.TokenSnapshot = map[string]int{}
	}
	if s.Nudge.LastShownByTier == nil {
		s.Nudge.LastShownByTier = map[Tier]int{}
	}
	if s.NextBlockID < 1 {
		s.NextBlockID = 1
	}
}
