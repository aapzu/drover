package ui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/aapzu/drover/internal/store"
)

const (
	headerHeight       = 1
	footerHeight       = 1
	columnHeaderHeight = 2
	minColumnWidth     = 28
	minResizedWidth    = 16
	minPreviewHeight   = 6
	minBoardHeight     = 8
	laneDividerHeight  = 1
)

// colBox is a column's place on the board. y is relative to the top of the
// board, as the review lane sits in a row of its own below the others.
type colBox struct {
	index, x, y, width, height int
	first, slots               int
}

// layout is the screen geometry shared by View and mouse hit-testing.
type layout struct {
	bodyY, bodyH       int
	boardH             int
	boardW, assistantW int
	columnsW, quickW   int
	assistantFull      bool
	previewY, previewH int
	laneY, laneH       int
	cols               []colBox
	rows               [][]colBox
}

// firstShown is the position of the first card the board draws in column col.
func (l layout) firstShown(col int) int {
	for _, c := range l.cols {
		if c.index == col {
			return c.first
		}
	}
	return 0
}

// scrolledFirst is the first card shown in the cursor's column with room for
// slots cards: where it was scrolled to, moved only as far as needed to keep
// the selection in view.
func (m Model) scrolledFirst(slots int) int {
	first := 0
	if m.boardFirstCol == m.columns()[m.col].ID {
		first = m.boardFirst
	}
	sel := m.selectedIndex()
	return clamp(first, max(0, sel-slots+1), min(sel, max(0, len(m.tasksForColumn(m.col))-slots)))
}

func (m Model) bodyHeight() int { return max(0, m.height-headerHeight-footerHeight) }

func (m Model) layout() layout {
	l := layout{bodyY: headerHeight, bodyH: m.bodyHeight()}
	l.assistantW, l.boardW = m.assistantWidth(), m.boardWidth()
	l.quickW = m.quickWidth()
	l.columnsW = m.columnsWidth()
	l.assistantFull = m.assist.full && l.assistantW > 0
	if !m.prefs.HidePreview && !l.assistantFull && l.bodyH >= minPreviewHeight+minBoardHeight {
		h := m.prefs.PreviewHeight
		if h == 0 {
			h = l.bodyH * 2 / 5
		}
		l.previewH = clamp(h, minPreviewHeight, l.bodyH-minBoardHeight)
	}
	l.boardH = l.bodyH - l.previewH
	l.previewY = l.bodyY + l.boardH

	lanes := m.lanes()
	heights := laneHeights(l.boardH, len(lanes), m.prefs.Density.cardHeight(), m.prefs.ReviewLaneHeight)
	y := 0
	for k, idxs := range lanes {
		start, widths := m.columnWindow(idxs)
		top, height := y, heights[k]
		if k > 0 && heights[k] > laneDividerHeight {
			l.laneY, l.laneH = y, heights[k]
			top, height = y+laneDividerHeight, heights[k]-laneDividerHeight
		}
		slots := max(1, (height-columnHeaderHeight)/m.prefs.Density.cardHeight())
		var row []colBox
		x := 0
		for j, w := range widths {
			i := idxs[start+j]
			box := colBox{index: i, x: x, y: top, width: w, height: height, slots: slots}
			if i == m.col {
				box.first = m.scrolledFirst(slots)
			}
			row = append(row, box)
			x += w
		}
		l.rows = append(l.rows, row)
		l.cols = append(l.cols, row...)
		y += heights[k]
	}
	return l
}

// laneHeights splits the board's height between its lanes. The review lane's
// share includes its divider. It gets pref rows when set, else two fifths, but
// at least room for a card, up to half the board.
func laneHeights(total, lanes, cardHeight, pref int) []int {
	if lanes < 2 {
		return []int{total}
	}
	lo, hi := laneBounds(total)
	review := max(total*2/5, min(total/2, laneDividerHeight+columnHeaderHeight+cardHeight))
	if pref > 0 && lo <= hi {
		review = clamp(pref, lo, hi)
	}
	return []int{total - review, review}
}

// laneBounds is the smallest and largest height of the review lane, divider
// included, that leaves each lane its header and a row of cards. lo > hi when
// the board is too short to resize.
func laneBounds(total int) (lo, hi int) {
	return laneDividerHeight + columnHeaderHeight + 1, total - columnHeaderHeight - 1
}

// columnWindow picks the columns of one lane, given by their indexes, that fit
// around the selected one, and their widths. start is a position in idxs.
// Resized columns keep their width; the rest share what is left.
func (m Model) columnWindow(idxs []int) (start int, widths []int) {
	cols, width := m.columns(), m.columnsWidth()
	if len(idxs) == 0 || width <= 0 {
		return 0, nil
	}
	want := func(k int) (int, bool) {
		if w, ok := m.prefs.ColumnWidths[cols[idxs[k]].ID]; ok {
			return clamp(w, minResizedWidth, width), true
		}
		return minColumnWidth, false
	}
	cur := max(0, slices.Index(idxs, m.col))
	start, end := cur, cur+1
	used, _ := want(cur)
	for grew := true; grew; {
		grew = false
		if end < len(idxs) {
			if w, _ := want(end); used+w <= width {
				used += w
				end++
				grew = true
			}
		}
		if start > 0 {
			if w, _ := want(start - 1); used+w <= width {
				used += w
				start--
				grew = true
			}
		}
	}

	var auto []int
	for i := start; i < end; i++ {
		w, fixed := want(i)
		widths = append(widths, w)
		if !fixed {
			auto = append(auto, i-start)
		}
	}
	if len(auto) == 0 {
		return start, widths
	}
	slack := width - used
	for k, i := range auto {
		widths[i] += slack / len(auto)
		if k == len(auto)-1 {
			widths[i] += slack % len(auto)
		}
	}
	return start, widths
}

type hitKind int

const (
	hitNone hitKind = iota
	hitCard
	hitColumn
	hitColumnEdge
	hitLaneEdge
	hitPreview
	hitPreviewEdge
	hitAssistant
	hitAssistantEdge
	hitAssistantTitle
	hitQuick
	hitMergeChip
)

type hit struct {
	kind hitKind
	col  int
	box  colBox
	task *store.Task
}

// previewCell is the 1-based pane cell under the pointer, clamped to the preview.
func (l layout) previewCell(msg tea.MouseMsg) (x, y int) {
	return clamp(msg.X, 1, l.boardW-2), clamp(msg.Y-l.previewY, 1, l.previewH-2)
}

// assistantCell is the 1-based pane cell under the pointer, clamped to the assistant panel.
func (l layout) assistantCell(msg tea.MouseMsg) (x, y int) {
	return clamp(msg.X-l.boardW, 1, l.assistantW-2), clamp(msg.Y-l.bodyY, 1, l.bodyH-2)
}

func (l layout) hitTest(m Model, x, y int) hit {
	if y == m.height-1 {
		if from, to, ok := m.mergeChipSpan(); ok && x >= from && x < to {
			return hit{kind: hitMergeChip}
		}
		return hit{}
	}
	if l.assistantW > 0 && x >= l.boardW && y >= l.bodyY && y < l.bodyY+l.bodyH {
		switch {
		case x == l.boardW && !l.assistantFull:
			return hit{kind: hitAssistantEdge}
		case y == l.bodyY:
			return hit{kind: hitAssistantTitle}
		}
		return hit{kind: hitAssistant}
	}
	if l.previewH > 0 && y >= l.previewY && y < l.previewY+l.previewH {
		if y == l.previewY {
			return hit{kind: hitPreviewEdge}
		}
		return hit{kind: hitPreview}
	}
	if y < l.bodyY || y >= l.bodyY+l.boardH {
		return hit{}
	}
	if l.quickW > 0 && x >= l.columnsW {
		h := hit{kind: hitQuick}
		tasks := m.quickTasks()
		rows := quickRows(l.boardH)
		start := m.quickStart(rows)
		row := (y - l.bodyY - 1) / quickRowHeight
		if y > l.bodyY && row < rows && start+row < len(tasks) {
			h.task = tasks[start+row]
		}
		return h
	}
	if l.laneH > 0 && y == l.bodyY+l.laneY {
		return hit{kind: hitLaneEdge}
	}
	for _, c := range l.cols {
		if x < c.x || x >= c.x+c.width || y < l.bodyY+c.y || y >= l.bodyY+c.y+c.height {
			continue
		}
		// The two cells right of the cards are the column's resize handle.
		if x >= c.x+c.width-2 {
			return hit{kind: hitColumnEdge, col: c.index, box: c}
		}
		h := hit{kind: hitColumn, col: c.index, box: c}
		row := y - l.bodyY - c.y - columnHeaderHeight
		if row < 0 {
			return h
		}
		k := row / m.prefs.Density.cardHeight()
		tasks := m.tasksForColumn(c.index)
		if k < c.slots && c.first+k < len(tasks) {
			h.kind, h.task = hitCard, tasks[c.first+k]
		}
		return h
	}
	return hit{}
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}
