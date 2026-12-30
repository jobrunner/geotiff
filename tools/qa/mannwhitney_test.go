package main

import (
	"math"
	"testing"
)

func near(a, b, rel float64) bool {
	return math.Abs(a-b) <= rel*math.Abs(b)
}

func TestMannWhitneyExact(t *testing.T) {
	// Complete separation of two samples of ten: only one of the
	// C(20, 10) = 184756 equally likely orderings gives U = 100, so
	// p = 1/184756 = 5.41254411223451e-06.
	head := []float64{11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	base := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	u, p := MannWhitneyGreater(head, base)
	if u != 100 || !near(p, 1.0/184756, 1e-12) {
		t.Errorf("separated: U %g p %g, want U 100 p %g", u, p, 1.0/184756)
	}
	// The reverse ordering gives U = 0 and p = 1.
	if u, p := MannWhitneyGreater(base, head); u != 0 || p != 1 {
		t.Errorf("reversed: U %g p %g, want U 0 p 1", u, p)
	}
	// Unequal sizes without ties: U = 19 of 30. Reference value from R 4,
	// wilcox.test(c(1.5,2.5,6,7,9), c(1,2,3,4,5,8), alternative="greater",
	// exact=TRUE)$p.value = 0.268398268398268 (= sum(dwilcox(19:30, 5, 6))).
	if u, p := MannWhitneyGreater([]float64{1.5, 2.5, 6, 7, 9}, []float64{1, 2, 3, 4, 5, 8}); u != 19 || !near(p, 0.268398268398268, 1e-12) {
		t.Errorf("5:6: U %g p %g, want U 19 p 0.268398268398268", u, p)
	}
}

func TestMannWhitneyIdentical(t *testing.T) {
	s := []float64{5, 5, 5, 5, 5, 5, 5, 5, 5, 5}
	if _, p := MannWhitneyGreater(s, s); p < 0.5 {
		t.Errorf("all equal: p %g, want >= 0.5", p)
	}
	s = []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if u, p := MannWhitneyGreater(s, s); u != 50 || p < 0.5 {
		t.Errorf("identical samples: U %g p %g, want U 50 p >= 0.5", u, p)
	}
}

func TestMannWhitneyTies(t *testing.T) {
	// head 3 4 4 5 6, base 1 2 3 3 4. Computed by hand: U counts the pairs
	// with head > base and half the ties: 3 → 2 + 2·0.5, each 4 → 4 + 0.5,
	// 5 → 5, 6 → 5, so U = 22. Tie groups {3,3,3} and {4,4,4} give
	// Σ(t³ − t) = 48, σ² = 25/12 · (11 − 48/90) = 21.80556,
	// z = (22 − 12.5 − 0.5)/σ = 1.92736, p = 1 − Φ(z) = 0.0269685.
	// R 4 agrees: wilcox.test(c(3,4,4,5,6), c(1,2,3,3,4),
	// alternative="greater", exact=FALSE, correct=TRUE)$p.value =
	// 0.0269684709917467.
	u, p := MannWhitneyGreater([]float64{3, 4, 4, 5, 6}, []float64{1, 2, 3, 3, 4})
	if u != 22 || !near(p, 0.0269684709917467, 1e-9) {
		t.Errorf("U %g p %.15g, want U 22 p 0.0269684709917467", u, p)
	}
}

func TestMannWhitneyLargeUsesNormal(t *testing.T) {
	// Eleven against ten without ties leaves the exact range. Reference
	// value from R 4: wilcox.test(12:22, 1:10, alternative="greater",
	// exact=FALSE, correct=TRUE)$p.value.
	head := []float64{12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22}
	base := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	u, p := MannWhitneyGreater(head, base)
	if u != 110 || !near(p, 6.20772303008169e-05, 1e-9) {
		t.Errorf("U %g p %.15g, want U 110 p 6.20772303008169e-05", u, p)
	}
}

func TestHolm(t *testing.T) {
	got := Holm([]float64{0.01, 0.04, 0.03})
	want := []float64{0.03, 0.06, 0.06}
	for i := range want {
		if !near(got[i], want[i], 1e-12) {
			t.Fatalf("Holm: %v, want %v", got, want)
		}
	}
	// Adjusted values are capped at 1 and keep the order of the inputs.
	got = Holm([]float64{0.5, 0.9, 0.2})
	if got[0] != 1 || got[1] != 1 || !near(got[2], 0.6, 1e-12) {
		t.Errorf("Holm: %v, want [1 1 0.6]", got)
	}
	if got := Holm(nil); len(got) != 0 {
		t.Errorf("Holm(nil): %v", got)
	}
}
