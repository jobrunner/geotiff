package main

// keptLines compares the lines a of the base with the lines b of the head
// and reports for every line of b whether it belongs to a longest common
// subsequence of a and b. A line of b that is not kept is added by the
// change; a line that moved counts as added at its new position. The
// common subsequence is found with the linear space variant of the Myers
// O((N+M)D) difference algorithm.
func keptLines(a, b []string) []bool {
	kept := make([]bool, len(b))
	for i, j := range matchLines(a, b) {
		kept[i] = j >= 0
	}
	return kept
}

// matchLines returns for every line of b the index of the line of a that
// the common subsequence of keptLines pairs it with, or -1 for a line of
// b that is not kept.
func matchLines(a, b []string) []int {
	d := lineDiff{a: a, b: b, match: make([]int, len(b))}
	for i := range d.match {
		d.match[i] = -1
	}
	d.compare(0, len(a), 0, len(b))
	return d.match
}

type lineDiff struct {
	a, b  []string
	match []int
}

// compare pairs the kept lines of b[b0:b1] with lines of a[a0:a1].
func (d *lineDiff) compare(a0, a1, b0, b1 int) {
	for a0 < a1 && b0 < b1 && d.a[a0] == d.b[b0] {
		d.match[b0] = a0
		a0++
		b0++
	}
	for a0 < a1 && b0 < b1 && d.a[a1-1] == d.b[b1-1] {
		d.match[b1-1] = a1 - 1
		a1--
		b1--
	}
	if a0 == a1 || b0 == b1 {
		return
	}
	x0, y0, x1, y1 := d.middleSnake(a0, a1, b0, b1)
	for y := y0; y < y1; y++ {
		d.match[y] = x0 + y - y0
	}
	d.compare(a0, x0, b0, y0)
	d.compare(x1, a1, y1, b1)
}

// middleSnake returns the start (x0, y0) and the end (x1, y1) of the
// diagonal run in the middle of a shortest edit path from (a0, b0) to
// (a1, b1). It searches forward from the start and backward from the end
// at the same time until both searches meet. The callers trim common
// prefixes and suffixes first, so the edit distance is at least 2 and the
// two halves are strictly smaller than the whole.
func (d *lineDiff) middleSnake(a0, a1, b0, b1 int) (x0, y0, x1, y1 int) {
	n, m := a1-a0, b1-b0
	delta := n - m
	odd := delta%2 != 0
	limit := (n + m + 1) / 2
	off := limit + 1
	// fwd[off+k] is the furthest x reached on diagonal k = x-y from the
	// start; bwd[off+c] is the furthest distance u reached from the end on
	// diagonal c = u-v of the reversed sequences, which is diagonal
	// delta-c of the forward search.
	fwd := make([]int, 2*off+1)
	bwd := make([]int, 2*off+1)
	for e := 0; e <= limit; e++ {
		for k := -e; k <= e; k += 2 {
			var x int
			if k == -e || (k != e && fwd[off+k-1] < fwd[off+k+1]) {
				x = fwd[off+k+1]
			} else {
				x = fwd[off+k-1] + 1
			}
			y := x - k
			sx, sy := x, y
			for x < n && y < m && d.a[a0+x] == d.b[b0+y] {
				x++
				y++
			}
			fwd[off+k] = x
			if c := delta - k; odd && c >= -(e-1) && c <= e-1 && x+bwd[off+c] >= n {
				return a0 + sx, b0 + sy, a0 + x, b0 + y
			}
		}
		for c := -e; c <= e; c += 2 {
			var u int
			if c == -e || (c != e && bwd[off+c-1] < bwd[off+c+1]) {
				u = bwd[off+c+1]
			} else {
				u = bwd[off+c-1] + 1
			}
			v := u - c
			su, sv := u, v
			for u < n && v < m && d.a[a1-1-u] == d.b[b1-1-v] {
				u++
				v++
			}
			bwd[off+c] = u
			if k := delta - c; !odd && k >= -e && k <= e && u+fwd[off+k] >= n {
				return a1 - u, b1 - v, a1 - su, b1 - sv
			}
		}
	}
	panic("linediff: the searches did not meet")
}
