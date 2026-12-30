package main

import (
	"math"
	"slices"
	"sort"
)

// exactMaxN is the largest sample size for which MannWhitneyGreater
// computes the exact p-value; beyond it, and with ties, it uses the normal
// approximation.
const exactMaxN = 10

// MannWhitneyGreater tests one-sided whether head tends to be larger than
// base (Mann-Whitney U test, also Wilcoxon rank-sum test). u counts the
// pairs (h, b) with h > b plus half the pairs with h = b; p is the
// probability of a U at least that large if both samples come from the
// same distribution.
//
// For samples of at most ten values each and without ties, p is exact: it
// is read from the distribution of U over all C(n₁+n₂, n₁) orderings.
// Otherwise p uses the normal approximation with tie correction of the
// variance and a continuity correction of 0.5, as R's wilcox.test(exact =
// FALSE, correct = TRUE). If every value is equal, the variance is zero and
// p is 1. An empty sample yields u = 0 and p = 1.
func MannWhitneyGreater(head, base []float64) (u float64, p float64) {
	n1, n2 := len(head), len(base)
	if n1 == 0 || n2 == 0 {
		return 0, 1
	}
	for _, h := range head {
		for _, b := range base {
			switch {
			case h > b:
				u++
			case h == b:
				u += 0.5
			}
		}
	}
	all := make([]float64, 0, n1+n2)
	all = append(append(all, head...), base...)
	slices.Sort(all)
	var ties float64
	for i := 0; i < len(all); {
		j := i + 1
		for j < len(all) && all[j] == all[i] {
			j++
		}
		t := float64(j - i)
		ties += t*t*t - t
		i = j
	}
	if ties == 0 && n1 <= exactMaxN && n2 <= exactMaxN {
		return u, exactUpperTail(n1, n2, int(u))
	}
	fn1, fn2, n := float64(n1), float64(n2), float64(n1+n2)
	mean := fn1 * fn2 / 2
	variance := fn1 * fn2 / 12 * ((n + 1) - ties/(n*(n-1)))
	if variance <= 0 {
		return u, 1
	}
	z := (u - mean - 0.5) / math.Sqrt(variance)
	return u, 0.5 * math.Erfc(z/math.Sqrt2)
}

// exactUpperTail returns P(U >= u) for samples of n1 and n2 values without
// ties. f[m][k] holds, for the current n, the number of orderings of
// m values of the first and n of the second sample with U = k; the
// recursion f(m, n, k) = f(m−1, n, k−n) + f(m, n−1, k) adds the case where
// the largest value belongs to the first sample (it exceeds all n values
// of the second) and the case where it belongs to the second.
func exactUpperTail(n1, n2, u int) float64 {
	maxU := n1 * n2
	// Second-sample size 0: one ordering with U = 0 for every m.
	f := make([][]float64, n1+1)
	for m := range f {
		f[m] = make([]float64, maxU+1)
		f[m][0] = 1
	}
	for n := 1; n <= n2; n++ {
		next := make([][]float64, n1+1)
		next[0] = make([]float64, maxU+1)
		next[0][0] = 1
		for m := 1; m <= n1; m++ {
			next[m] = make([]float64, maxU+1)
			for k := 0; k <= m*n; k++ {
				v := f[m][k]
				if k >= n {
					v += next[m-1][k-n]
				}
				next[m][k] = v
			}
		}
		f = next
	}
	var tail, total float64
	for k, c := range f[n1] {
		total += c
		if k >= u {
			tail += c
		}
	}
	return tail / total
}

// Holm returns the p-values adjusted for multiple comparisons by the
// Holm-Bonferroni step-down method, in the order of the input: the i-th
// smallest of m values is multiplied by m−i+1, the products are made
// non-decreasing in that order and capped at 1. Rejecting every hypothesis
// whose adjusted value is below α keeps the family-wise error rate at α.
func Holm(p []float64) []float64 {
	m := len(p)
	idx := make([]int, m)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return p[idx[a]] < p[idx[b]] })
	out := make([]float64, m)
	running := 0.0
	for rank, i := range idx {
		running = max(running, min(1, float64(m-rank)*p[i]))
		out[i] = running
	}
	return out
}
