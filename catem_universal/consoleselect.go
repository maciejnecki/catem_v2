package main

import (
	"io"
	"strings"

	"gioui.org/io/clipboard"
)

// consoleSelection is the range of terminal lines selected with the mouse,
// from anchor (where the press was) to end (where the pointer is now), in
// line numbers Console.Dropped+index so it stays on the same lines while old
// ones are trimmed.
type consoleSelection struct {
	anchor, end int
	active      bool
}

// Range is the selection as indices into console.Lines, from <= to, clamped
// to the lines still kept; ok is false with no selection or when every
// selected line is gone.
func (selection consoleSelection) Range(console *Console) (from, to int, ok bool) {
	if !selection.active {
		return 0, 0, false
	}
	from, to = min(selection.anchor, selection.end)-console.Dropped, max(selection.anchor, selection.end)-console.Dropped
	from, to = max(from, 0), min(to, len(console.Lines)-1)
	return from, to, from <= to
}

// Count is how many lines the selection covers now.
func (selection consoleSelection) Count(console *Console) int {
	from, to, ok := selection.Range(console)
	if !ok {
		return 0
	}
	return to - from + 1
}

// Contains reports whether console.Lines[index] is selected.
func (selection consoleSelection) Contains(console *Console, index int) bool {
	from, to, ok := selection.Range(console)
	return ok && index >= from && index <= to
}

// consoleRow is where one terminal line was drawn in the last frame, in
// pixels from the top of the list.
type consoleRow struct {
	index, top, bottom int
}

// consoleRows lays out rows from the list position: the first visible line
// starts offset pixels above the top, the following ones are stacked by the
// heights recorded while drawing them; it stops at the first line not drawn.
func consoleRows(first, offset int, heights map[int]int) []consoleRow {
	var rows []consoleRow
	top := -offset
	for index := first; ; index++ {
		height, drawn := heights[index]
		if !drawn {
			return rows
		}
		rows = append(rows, consoleRow{index: index, top: top, bottom: top + height})
		top += height
	}
}

// rowAt is the line at y: above the first row the first one and below the
// last row the last one, for drags past the edge. below reports y under the
// last line (a press there clears the selection); ok is false with no rows.
func rowAt(rows []consoleRow, y int) (index int, below, ok bool) {
	if len(rows) == 0 {
		return 0, true, false
	}
	if y < rows[0].top {
		return rows[0].index, false, true
	}
	for _, row := range rows {
		if y < row.bottom {
			return row.index, false, true
		}
	}
	return rows[len(rows)-1].index, true, true
}

// copyToClipboard puts text on the system clipboard.
func copyToClipboard(gtx C, text string) {
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(text))})
}
