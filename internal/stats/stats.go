package stats

import (
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
)

// SampleSummary holds descriptive statistics and Tukey 1.5*IQR outliers for a numeric sample.
type SampleSummary struct {
	N        int       `json:"n"`
	Mean     float64   `json:"mean"`
	Median   float64   `json:"median"`
	StdDev   float64   `json:"std_dev"`
	Min      float64   `json:"min"`
	Max      float64   `json:"max"`
	IQR      float64   `json:"iqr"`
	Outliers []float64 `json:"outliers,omitempty"`
}

// StatDiff captures the statistical comparison between a baseline sample and a candidate sample.
type StatDiff struct {
	BaseN        int       `json:"base_n"`
	CandN        int       `json:"cand_n"`
	BaseMedian   float64   `json:"base_median"`
	CandMedian   float64   `json:"cand_median"`
	DeltaPct     float64   `json:"delta_pct"`
	CILowPct     float64   `json:"ci_low_pct"`
	CIHighPct    float64   `json:"ci_high_pct"`
	PValue       float64   `json:"p_value"`
	WelchP       float64   `json:"welch_p"`
	MannWhitneyP float64   `json:"mann_whitney_p"`
	Test         string    `json:"test"` // "welch", "mann-whitney", or "none"
	Significant  bool      `json:"significant"`
	OutliersBase []float64 `json:"outliers_base,omitempty"`
	OutliersCand []float64 `json:"outliers_cand,omitempty"`
}

const (
	defaultBootstrapIters = 2000
	defaultBootstrapSeed  = 20260401
	significanceAlpha     = 0.05
)

// filterFinite returns a new slice containing only finite values (excluding NaN and +/-Inf).
func filterFinite(xs []float64) []float64 {
	if len(xs) == 0 {
		return nil
	}
	out := make([]float64, 0, len(xs))
	for _, x := range xs {
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			out = append(out, x)
		}
	}
	return out
}

// Summary computes N, Mean, Median, sample StdDev, Min, Max, IQR, and Tukey 1.5*IQR Outliers.
// It does not mutate xs and ignores non-finite values.
func Summary(xs []float64) SampleSummary {
	clean := filterFinite(xs)
	n := len(clean)
	if n == 0 {
		return SampleSummary{}
	}
	sort.Float64s(clean)

	mean, variance := meanVariance(clean)
	stdDev := 0.0
	if n >= 2 && variance > 0 {
		stdDev = math.Sqrt(variance)
	}

	q1 := quantileSorted(clean, 0.25)
	med := quantileSorted(clean, 0.50)
	q3 := quantileSorted(clean, 0.75)
	iqr := q3 - q1

	var outliers []float64
	if n >= 4 {
		lowFence := q1 - 1.5*iqr
		highFence := q3 + 1.5*iqr
		for _, v := range clean {
			if v < lowFence || v > highFence {
				outliers = append(outliers, v)
			}
		}
	}

	return SampleSummary{
		N:        n,
		Mean:     mean,
		Median:   med,
		StdDev:   stdDev,
		Min:      clean[0],
		Max:      clean[n-1],
		IQR:      iqr,
		Outliers: outliers,
	}
}

// meanVariance computes the arithmetic mean and unbiased sample variance (N-1 denominator)
// using Welford's numerically stable one-pass algorithm.
func meanVariance(xs []float64) (mean, variance float64) {
	n := len(xs)
	if n == 0 {
		return 0, 0
	}
	var m, m2 float64
	for i, x := range xs {
		delta := x - m
		m += delta / float64(i+1)
		delta2 := x - m
		m2 += delta * delta2
	}
	if n < 2 {
		return m, 0
	}
	v := m2 / float64(n-1)
	if v < 0 {
		v = 0
	}
	return m, v
}

// quantileSorted computes the p-th quantile (p in [0, 1]) on a non-empty sorted slice
// using R/NumPy Type 7 linear interpolation.
func quantileSorted(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 || p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	idx := p * float64(n-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return sorted[lo]
	}
	frac := idx - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}

// WelchTTest returns the exact two-tailed p-value for Welch's unequal-variances t-test
// using Welch-Satterthwaite degrees of freedom and the regularized incomplete beta function.
// Returns 1.0 if either sample has fewer than 2 finite values.
func WelchTTest(a, b []float64) float64 {
	ca := filterFinite(a)
	cb := filterFinite(b)
	n1, n2 := len(ca), len(cb)
	if n1 < 2 || n2 < 2 {
		return 1.0
	}

	m1, v1 := meanVariance(ca)
	m2, v2 := meanVariance(cb)

	se1 := v1 / float64(n1)
	se2 := v2 / float64(n2)
	seSum := se1 + se2

	if seSum == 0 {
		if m1 == m2 {
			return 1.0
		}
		return 0.0
	}

	t := math.Abs(m1-m2) / math.Sqrt(seSum)
	if t == 0 {
		return 1.0
	}

	denom := (se1*se1)/float64(n1-1) + (se2*se2)/float64(n2-1)
	if denom <= 0 {
		return 1.0
	}
	df := (seSum * seSum) / denom
	if df <= 0 || math.IsNaN(df) || math.IsInf(df, 0) {
		return 1.0
	}

	x := df / (df + t*t)
	p := regularizedIncompleteBeta(df/2.0, 0.5, x)
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return 1.0
	}
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// regularizedIncompleteBeta computes I_x(a, b) via math.Lgamma and modified Lentz continued fraction.
func regularizedIncompleteBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lgAB, _ := math.Lgamma(a + b)
	lgA, _ := math.Lgamma(a)
	lgB, _ := math.Lgamma(b)
	logBT := lgAB - lgA - lgB + a*math.Log(x) + b*math.Log(1.0-x)
	bt := math.Exp(logBT)

	if x < (a+1.0)/(a+b+2.0) {
		return bt * betaContinuedFraction(a, b, x) / a
	}
	return 1.0 - bt*betaContinuedFraction(b, a, 1.0-x)/b
}

// betaContinuedFraction evaluates the continued fraction for I_x(a, b) using modified Lentz's algorithm.
func betaContinuedFraction(a, b, x float64) float64 {
	const (
		maxIter = 200
		eps     = 3e-12
		fpMin   = 1e-300
	)
	qab := a + b
	qap := a + 1.0
	qam := a - 1.0

	c := 1.0
	d := 1.0 - qab*x/qap
	if math.Abs(d) < fpMin {
		d = fpMin
	}
	d = 1.0 / d
	h := d

	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := 2.0 * mf

		// Even step
		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		h *= d * c

		// Odd step
		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		del := d * c
		h *= del

		if math.Abs(del-1.0) < eps {
			break
		}
	}
	return h
}

// MannWhitneyU returns the two-tailed p-value for the Mann-Whitney U (Wilcoxon rank-sum) test.
// For small untied samples (n1 <= 12 and n2 <= 12) it uses exact dynamic programming;
// otherwise (or when ties exist) it uses the tie-corrected normal approximation with continuity correction.
func MannWhitneyU(a, b []float64) float64 {
	ca := filterFinite(a)
	cb := filterFinite(b)
	n1, n2 := len(ca), len(cb)
	if n1 == 0 || n2 == 0 {
		return 1.0
	}

	type obs struct {
		val   float64
		group uint8
	}
	total := n1 + n2
	all := make([]obs, 0, total)
	for _, v := range ca {
		all = append(all, obs{val: v, group: 0})
	}
	for _, v := range cb {
		all = append(all, obs{val: v, group: 1})
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].val < all[j].val
	})

	var rankSum1 float64
	var tieCorrectionSum float64
	hasTies := false

	for i := 0; i < total; {
		j := i + 1
		for j < total && all[j].val == all[i].val {
			j++
		}
		t := j - i
		if t > 1 {
			hasTies = true
			tf := float64(t)
			tieCorrectionSum += tf*tf*tf - tf
		}
		// 1-based average rank for indices [i, j-1] is (i+1 + j) / 2.0
		avgRank := float64(i+1+j) / 2.0
		for k := i; k < j; k++ {
			if all[k].group == 0 {
				rankSum1 += avgRank
			}
		}
		i = j
	}

	fn1, fn2 := float64(n1), float64(n2)
	u1 := rankSum1 - fn1*(fn1+1.0)/2.0
	u2 := fn1*fn2 - u1
	u := math.Min(u1, u2)
	if u < 0 {
		u = 0
	}

	// Exact DP for small untied samples.
	if !hasTies && n1 <= 12 && n2 <= 12 {
		return mannWhitneyExact(n1, n2, int(math.Round(u)))
	}

	// Tie-corrected normal approximation with continuity correction.
	fN := float64(total)
	if total <= 1 {
		return 1.0
	}
	meanU := (fn1 * fn2) / 2.0
	varTerm := (fN + 1.0) - tieCorrectionSum/(fN*(fN-1.0))
	varU := (fn1 * fn2 / 12.0) * varTerm
	if varU <= 0 {
		return 1.0
	}

	diff := math.Abs(u - meanU)
	if diff <= 0.5 {
		return 1.0
	}
	z := (diff - 0.5) / math.Sqrt(varU)
	p := math.Erfc(z / math.Sqrt2)
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// mannWhitneyExact computes the exact two-tailed p-value for Mann-Whitney U without ties.
func mannWhitneyExact(n1, n2, u int) float64 {
	maxU := n1 * n2
	if u < 0 {
		return 0
	}
	if u*2 >= maxU {
		return 1.0
	}

	// dp[j][k] = number of sequences with current i items from group 1, j from group 2, having U1 = k.
	dp := make([][]float64, n2+1)
	for j := range dp {
		dp[j] = make([]float64, maxU+1)
	}
	dp[0][0] = 1

	for i := 0; i <= n1; i++ {
		next := make([][]float64, n2+1)
		for j := range next {
			next[j] = make([]float64, maxU+1)
		}
		for j := 0; j <= n2; j++ {
			limit := i * j
			for k := 0; k <= limit; k++ {
				val := dp[j][k]
				if val == 0 {
					continue
				}
				// Place next item from group 2 (does not add to U1)
				if j+1 <= n2 {
					dp[j+1][k] += val
				}
				// Place next item from group 1 (beats all j items placed so far from group 2 -> adds j to U1)
				if i+1 <= n1 {
					next[j][k+j] += val
				}
			}
		}
		if i < n1 {
			dp = next
		}
	}

	totalWays := 0.0
	tailWays := 0.0
	for k := 0; k <= maxU; k++ {
		w := dp[n2][k]
		totalWays += w
		if k <= u {
			tailWays += w
		}
	}
	if totalWays <= 0 {
		return 1.0
	}
	p := 2.0 * (tailWays / totalWays)
	if p > 1.0 {
		return 1.0
	}
	if p < 0 {
		return 0
	}
	return p
}

// BootstrapCI computes a deterministic seeded 95% percentile bootstrap confidence interval
// for the percentage change in sample median from base to cand: ((median(cand) - median(base)) / median(base)) * 100.
func BootstrapCI(base, cand []float64, iters int, seed int64) (lowPct, highPct float64) {
	cb := filterFinite(base)
	cc := filterFinite(cand)
	if len(cb) == 0 || len(cc) == 0 {
		return 0, 0
	}
	if iters <= 0 {
		iters = defaultBootstrapIters
	}

	rng := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9e3779b97f4a7c15))
	nb, nc := len(cb), len(cc)
	bufB := make([]float64, nb)
	bufC := make([]float64, nc)
	deltas := make([]float64, iters)

	for i := 0; i < iters; i++ {
		for j := 0; j < nb; j++ {
			bufB[j] = cb[rng.IntN(nb)]
		}
		for j := 0; j < nc; j++ {
			bufC[j] = cc[rng.IntN(nc)]
		}
		sort.Float64s(bufB)
		sort.Float64s(bufC)
		medB := quantileSorted(bufB, 0.5)
		medC := quantileSorted(bufC, 0.5)
		deltas[i] = pctDelta(medB, medC)
	}

	sort.Float64s(deltas)
	return quantileSorted(deltas, 0.025), quantileSorted(deltas, 0.975)
}

func pctDelta(before, after float64) float64 {
	diff := after - before
	if before != 0 {
		return (diff / math.Abs(before)) * 100.0
	}
	if after > 0 {
		return 100.0
	}
	if after < 0 {
		return -100.0
	}
	return 0.0
}

// CompareSamples compares a baseline sample against a candidate sample, combining median percentage change,
// 95% bootstrap confidence interval, Welch's t-test, Mann-Whitney U test, and Tukey outlier detection.
// Significance requires n >= 2 in both samples, p < 0.05, and a 95% CI that strictly excludes 0.
func CompareSamples(base, cand []float64) StatDiff {
	sb := Summary(base)
	sc := Summary(cand)

	deltaPct := pctDelta(sb.Median, sc.Median)
	diff := StatDiff{
		BaseN:        sb.N,
		CandN:        sc.N,
		BaseMedian:   sb.Median,
		CandMedian:   sc.Median,
		DeltaPct:     deltaPct,
		PValue:       1.0,
		WelchP:       1.0,
		MannWhitneyP: 1.0,
		Test:         "none",
		OutliersBase: sb.Outliers,
		OutliersCand: sc.Outliers,
	}

	if sb.N == 0 || sc.N == 0 {
		return diff
	}

	ciLow, ciHigh := BootstrapCI(base, cand, defaultBootstrapIters, defaultBootstrapSeed)
	diff.CILowPct = ciLow
	diff.CIHighPct = ciHigh

	if sb.N < 2 || sc.N < 2 {
		return diff
	}

	welchP := WelchTTest(base, cand)
	mwP := MannWhitneyU(base, cand)
	diff.WelchP = welchP
	diff.MannWhitneyP = mwP

	// Use Mann-Whitney U when samples are large enough (n >= 5) and outliers are present;
	// otherwise use Welch's t-test (which retains statistical power for small n like 2..4 runs).
	hasOutliers := len(sb.Outliers) > 0 || len(sc.Outliers) > 0
	if hasOutliers && sb.N >= 5 && sc.N >= 5 {
		diff.Test = "mann-whitney"
		diff.PValue = mwP
	} else {
		diff.Test = "welch"
		diff.PValue = welchP
	}

	ciExcludesZero := (ciLow > 0 && ciHigh > 0) || (ciLow < 0 && ciHigh < 0)
	diff.Significant = diff.PValue < significanceAlpha && ciExcludesZero
	return diff
}

// FormatBenchstat renders the statistical diff in Go benchstat style,
// e.g. "-12.4% ± 1.8% (p=0.002, n=10)".
func (s StatDiff) FormatBenchstat() string {
	deltaStr := fmt.Sprintf("%+.1f%%", s.DeltaPct)
	if math.Abs(s.DeltaPct) < 0.05 {
		deltaStr = "0.0%"
	}

	margin := math.Abs(s.CIHighPct-s.CILowPct) / 2.0

	var pStr string
	if s.PValue < 0.001 {
		pStr = "p<0.001"
	} else {
		pStr = fmt.Sprintf("p=%.3f", s.PValue)
	}

	var nStr string
	if s.BaseN == s.CandN {
		nStr = fmt.Sprintf("n=%d", s.BaseN)
	} else {
		nStr = fmt.Sprintf("n=%d+%d", s.BaseN, s.CandN)
	}

	return fmt.Sprintf("%s ± %.1f%% (%s, %s)", deltaStr, margin, pStr, nStr)
}
