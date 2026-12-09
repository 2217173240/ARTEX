package noa

import "strings"

// Tool names the archive guidance may teach. They match the built-in tools
// (tool.NewRead, tool.NewGrep, tool.NewBash); noa does not import the tool
// package, so the names are mirrored here.
const (
	toolRead = "Read"
	toolGrep = "Grep"
	toolBash = "Bash"
)

// archiveAccess records which registered tools can reach archive files.
// known=false means the host did not say (nil tool list), which keeps the
// legacy Read + Grep text for backward compatibility.
type archiveAccess struct {
	known, read, grep, bash bool
}

func archiveAccessFor(tools []string) archiveAccess {
	if tools == nil {
		return archiveAccess{}
	}
	a := archiveAccess{known: true}
	for _, t := range tools {
		switch t {
		case toolRead:
			a.read = true
		case toolGrep:
			a.grep = true
		case toolBash:
			a.bash = true
		}
	}
	return a
}

// readable reports whether the session can open an archive file at all.
func (a archiveAccess) readable() bool { return !a.known || a.read || a.bash }

const archiveIntro = `THE ARCHIVE

Every compression writes the original content to a markdown file before the summary
replaces it in context. Nothing is ever lost.

Each summary in your context ends with a tag naming its archive:

  <noa-archive block="b6" tier="2" range="m00012-m00160" path="/abs/path/b6_....md"/>`

const archiveUnreadable = `These archive files exist on disk, but no tool available in this session can open
or search them. Treat each summary as the best surviving record of its range, and
say so when a detail you need was compressed away.`

const archiveTierChain = `Tier-2 and tier-3 archives do not contain raw messages — they contain the summaries
of the blocks they absorbed, each with a path to its own archive. Follow the chain
down one level at a time to reach the original messages.`

// renderArchiveSection renders THE ARCHIVE from the registered tools: it only
// ever names a tool the session actually has.
func renderArchiveSection(a archiveAccess) string {
	if !a.known {
		return sectionArchive
	}
	if !a.readable() {
		return archiveIntro + "\n\n" + archiveUnreadable
	}
	parts := []string{archiveIntro}
	if a.read {
		parts = append(parts, "To recover original text, read that path with the Read tool.")
	} else {
		parts = append(parts, `To recover original text, print that path with Bash:

  Bash(command="cat <path>")`)
	}
	parts = append(parts, archiveTierChain)
	switch {
	case a.grep:
		parts = append(parts, `To search across compressed history, grep the archive directory:

  Grep(pattern="refresh token", path="<archive root>")`)
	case a.bash:
		parts = append(parts, `To search across compressed history, grep the archive directory:

  Bash(command="grep -rn 'refresh token' <archive root>")`)
	}
	if a.grep || a.bash {
		parts = append(parts, `Read the archive when a detail actually matters. Reading pulls that content back
into context, so read the specific file you need rather than everything — and
prefer grepping first to find out which file is worth reading.`)
	} else {
		parts = append(parts, `Read the archive when a detail actually matters. Reading pulls that content back
into context, so read the specific file you need rather than everything.`)
	}
	return strings.Join(parts, "\n\n")
}

const summariesArchiveAdvice = `- Summaries are lossy and may contain errors. When a detail matters, read the
  archive file named in the summary's <noa-archive path="..."/> tag rather than
  trusting the summary.`

const summariesArchiveUnreadable = `- Summaries are lossy and may contain errors. The original of each range is
  archived on disk, but this session cannot open it, so treat details in a summary
  as unverified.`

// renderSummariesSection adjusts the archive advice in COMPRESSION SUMMARIES
// IN CONTEXT when the session has no tool that can open an archive.
func renderSummariesSection(a archiveAccess) string {
	if a.readable() {
		return sectionSummariesInContext
	}
	return strings.Replace(sectionSummariesInContext, summariesArchiveAdvice, summariesArchiveUnreadable, 1)
}

const addendumAccessDefault = `If you later need the exact original text, read that path with the Read tool, or
grep the archive directory. Never ask the user to re-paste history — it is on disk.`

const addendumUnreadable = `THE ARCHIVE IS NOT READABLE IN THIS SESSION

The original content of every range you compress is written to a markdown file on
disk, but no tool available in this session can open or search it. A detail you
drop cannot be recovered here: keep in the summary everything the rest of this task
still needs — file paths, decisions and their rationale, error signatures,
constraints, the user's goal, and the message refs of key anchors.`

// HowToCompressRulesFor renders HowToCompressRules with archive guidance that
// names only registered tools. A nil tool list returns HowToCompressRules
// unchanged.
func HowToCompressRulesFor(tools []string) string {
	a := archiveAccessFor(tools)
	if !a.known {
		return HowToCompressRules
	}
	if !a.readable() {
		return strings.Replace(HowToCompressRules, archiveAddendum, addendumUnreadable, 1)
	}
	var read, search string
	if a.read {
		read = "read that path with the Read tool"
	} else {
		read = `print that path with Bash (cat)`
	}
	switch {
	case a.grep:
		search = "grep the archive directory with Grep"
	case a.bash:
		search = "grep the archive directory with Bash (grep -rn)"
	}
	access := "If you later need the exact original text, " + read
	if search != "" {
		access += ", or\n" + search
	}
	access += ". Never ask the user to re-paste history — it is on disk."
	return strings.Replace(HowToCompressRules, addendumAccessDefault, access, 1)
}
