package report

import "math"

// PctDelta returns the percentage change from before to after:
// ((after - before) / |before|) * 100.
// When before == 0, it returns 100 if after > 0, -100 if after < 0, and 0 if after == 0.
// Non-finite inputs or results are safely clamped to 0.
func PctDelta(before, after float64) float64 {
	if math.IsNaN(before) || math.IsNaN(after) || math.IsInf(before, 0) || math.IsInf(after, 0) {
		return 0
	}
	if before == 0 {
		switch {
		case after > 0:
			return 100.0
		case after < 0:
			return -100.0
		default:
			return 0
		}
	}
	pct := ((after - before) / math.Abs(before)) * 100.0
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	return pct
}
