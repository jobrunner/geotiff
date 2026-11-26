package crs

import "math"

// Auxiliary latitude helpers shared by several projections. e is the first
// eccentricity, es = e^2.

// eatanhe returns e * atanh(e * x).
func eatanhe(x, e float64) float64 {
	if e == 0 {
		return 0
	}
	return e * math.Atanh(e*x)
}

// taupf returns tan(chi) for tau = tan(phi), where chi is the conformal
// latitude (Karney 2011, eq. 7-9).
func taupf(tau, e float64) float64 {
	tau1 := math.Hypot(1, tau)
	sig := math.Sinh(eatanhe(tau/tau1, e))
	return math.Hypot(1, sig)*tau - sig*tau1
}

// tauf inverts taupf with Newton's method (Karney 2011, eq. 19-21): it
// returns tan(phi) for taup = tan(chi).
func tauf(taup, e float64) float64 {
	const tol = 1.4901161193847656e-08 / 10 // sqrt(eps)/10
	const tmax = 2 / 1.4901161193847656e-08
	e2m := 1 - e*e
	var tau float64
	if math.Abs(taup) > 70 {
		tau = taup * math.Exp(eatanhe(1, e))
	} else {
		tau = taup / e2m
	}
	if !(math.Abs(tau) < tmax) {
		return tau
	}
	stol := tol * math.Max(1, math.Abs(taup))
	for i := 0; i < 8; i++ {
		taupa := taupf(tau, e)
		dtau := (taup - taupa) * (1 + e2m*tau*tau) /
			(e2m * math.Hypot(1, tau) * math.Hypot(1, taupa))
		tau += dtau
		if !(math.Abs(dtau) >= stol) {
			break
		}
	}
	return tau
}

// isometric returns the isometric latitude psi = asinh(tan chi) for the
// geodetic latitude phi; +-Inf at the poles.
func isometric(phi, e float64) float64 {
	if math.Abs(phi) >= halfPi {
		return math.Copysign(math.Inf(1), phi)
	}
	return math.Asinh(taupf(math.Tan(phi), e))
}

// latFromIsometric inverts isometric.
func latFromIsometric(psi, e float64) float64 {
	if math.IsInf(psi, 0) {
		return math.Copysign(halfPi, psi)
	}
	return math.Atan(tauf(math.Sinh(psi), e))
}

// qsfn returns the authalic function q(phi) (EPSG GN7-2 "alpha"/"q"):
// (1-e^2) * (sin(phi)/(1-e^2 sin^2(phi)) + atanh(e sin(phi))/e).
func qsfn(sinphi, e float64) float64 {
	es := e * e
	if e < 1e-7 {
		return 2 * sinphi
	}
	return (1 - es) * (sinphi/(1-es*sinphi*sinphi) + math.Atanh(e*sinphi)/e)
}

// latFromQ inverts qsfn with Newton's method (Snyder 1987, eq. 3-16). qp is
// qsfn(1, e). It returns ok == false if q is out of range.
func latFromQ(q, qp, e float64) (phi float64, ok bool) {
	if !(math.Abs(q) <= qp*(1+1e-12)) {
		return 0, false
	}
	if math.Abs(q) >= qp*(1-1e-15) {
		return math.Copysign(halfPi, q), true
	}
	es := e * e
	if e < 1e-7 {
		return math.Asin(q / 2), true
	}
	phi = math.Asin(math.Max(-1, math.Min(1, q/qp)))
	for i := 0; i < 25; i++ {
		s, c := math.Sincos(phi)
		if c < 1e-15 {
			break
		}
		w := 1 - es*s*s
		d := w * w / (2 * c) * (q/(1-es) - s/w - math.Atanh(e*s)/e)
		phi += d
		if math.Abs(d) < 1e-15 {
			break
		}
	}
	return phi, finite(phi)
}
