package jara

import "krystof.liskovec/jara/internal/protocol"

// Laying out the changes pane goes through every line of up to 30 files, too
// slow to repeat for each frame. The rows are kept with what they were built
// from and rebuilt only when that changes.

type chatDiffBuilt struct {
	changes        []protocol.FileChange // copied, so edits in place are noticed
	git            bool
	omitted, fresh int
	lines          []chatDiffLine
	generation     int // counts layouts, so painted rows know theirs
}

// chatDiffPaint keeps the pane's painted rows while it is still, since the
// conversation beside it redraws far more often than the pane changes.
type chatDiffPaint struct {
	key  chatDiffPaintKey
	rows []string
}

type chatDiffPaintKey struct {
	generation, start, width, height int // the layout painted, and where
	palette                          menuPalette
	color                            bool
	title                            string
}

// chatDiffLines returns the pane's title row followed by its body rows. The
// layout does not depend on width; rows are cut to width when painted.
// Callers must not modify the rows.
func chatDiffLines(d *chatDiffState, _ int) []chatDiffLine {
	changes := d.visible()
	built := &d.built
	if built.lines != nil && built.git == d.git.available && built.omitted == d.git.omitted && built.fresh == d.fresh && chatSameFileChanges(built.changes, changes) {
		return built.lines
	}
	lines := buildChatDiffLines(d)
	*built = chatDiffBuilt{changes: append([]protocol.FileChange(nil), changes...), git: d.git.available,
		omitted: d.git.omitted, fresh: d.fresh, lines: lines, generation: built.generation + 1}
	return lines
}

// chatSameFileChanges compares two lists of changes. Unchanged diffs share
// their text, so the comparison is quick.
func chatSameFileChanges(a, b []protocol.FileChange) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !chatSameFileChange(a[i], b[i]) {
			return false
		}
	}
	return true
}
