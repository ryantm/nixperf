package stats

import (
	"math"
	"strings"
	"testing"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestSummaryAndOutliers(t *testing.T) {
	// Empty slice
	empty := Summary(nil)
	if empty.N != 0 || empty.Mean != 0 || empty.StdDev != 0 || len(empty.Outliers) != 0 {
		t.Fatalf("unexpected empty summary: %+v", empty)
	}

	// Single element
	one := Summary([]float64{42.5})
	if one.N != 1 || one.Mean != 42.5 || one.Median != 42.5 || one.StdDev != 0 || one.Min != 42.5 || one.Max != 42.5 || one.IQR != 0 {
		t.Fatalf("unexpected single-element summary: %+v", one)
	}

	// Non-mutation + Tukey 1.5*IQR outlier detection
	orig := []float64{100, 12, 14, 10, 15, 13, 16, 12}
	copyOrig := append([]float64(nil), orig...)
	s := Summary(orig)
	for i := range orig {
		if orig[i] != copyOrig[i] {
			t.Fatalf("Summary mutated input slice at %d", i)
		}
	}
	if s.N != 8 {
		t.Fatalf("expected N=8, got %d", s.N)
	}
	if !almostEqual(s.Median, 13.5, 1e-9) {
		t.Fatalf("expected Median=13.5, got %v", s.Median)
	}
	if !almostEqual(s.Mean, 24.0, 1e-9) {
		t.Fatalf("expected Mean=24.0, got %v", s.Mean)
	}
	if s.Min != 10 || s.Max != 100 {
		t.Fatalf("expected Min=10 Max=100, got Min=%v Max=%v", s.Min, s.Max)
	}
	// Sorted: [10, 12, 12, 13, 14, 15, 16, 100]
	// Type 7 quartiles: Q1 at idx 1.75 => 12.0; Q3 at idx 5.25 => 15.25; IQR = 3.25
	if !almostEqual(s.IQR, 3.25, 1e-9) {
		t.Fatalf("expected IQR=3.25, got %v", s.IQR)
	}
	if len(s.Outliers) != 1 || s.Outliers[0] != 100 {
		t.Fatalf("expected Outliers=[100], got %+v", s.Outliers)
	}

	// NaN / Inf filtering
	dirty := Summary([]float64{10, math.NaN(), 20, math.Inf(1), 30, math.Inf(-1)})
	if dirty.N != 3 || !almostEqual(dirty.Mean, 20, 1e-9) || !almostEqual(dirty.StdDev, 10, 1e-9) {
		t.Fatalf("expected NaN/Inf filtered summary N=3 Mean=20 StdDev=10, got %+v", dirty)
	}
}

func TestWelchTTestClosedFormAndTextbook(t *testing.T) {
	// Closed-form df=1 (Cauchy): a=[0,2] (mean=1, var=2, se1=1), b=[2,2] (mean=2, var=0, se2=0)
	// => t=1, df=1 => p = 1 - (2/pi)*atan(1) = 0.5 exactly
	p := WelchTTest([]float64{0, 2}, []float64{2, 2})
	if !almostEqual(p, 0.5, 1e-9) {
		t.Fatalf("df=1, t=1: expected p=0.5, got %.12f", p)
	}

	// Closed-form df=1, t=sqrt(3) => p = 1/3 exactly
	p = WelchTTest([]float64{0, 2}, []float64{1 + math.Sqrt(3), 1 + math.Sqrt(3)})
	if !almostEqual(p, 1.0/3.0, 1e-9) {
		t.Fatalf("df=1, t=sqrt(3): expected p=1/3, got %.12f", p)
	}

	// Closed-form df=2: a=[0,1,2] (n=3, mean=1, var=1, se1=1/3), b=[1+sqrt(2/3), 1+sqrt(2/3)] (var=0)
	// => t=sqrt(2), df=2 => p = 1 - t/sqrt(t^2+2) = 1 - sqrt(2)/2
	wantDF2 := 1.0 - math.Sqrt2/2.0
	p = WelchTTest([]float64{0, 1, 2}, []float64{1 + math.Sqrt(2.0/3.0), 1 + math.Sqrt(2.0/3.0)})
	if !almostEqual(p, wantDF2, 1e-9) {
		t.Fatalf("df=2, t=sqrt(2): expected p=%.12f, got %.12f", wantDF2, p)
	}

	// Textbook critical value: df=10, t=2.2281388519649385 => two-tailed p=0.05 exactly
	// Construct a of length 11 with mean=0 and sample variance = 11 (so se1 = var/n = 1.0, df = 10)
	// Numbers {-5,-4,-3,-2,-1,0,1,2,3,4,5}: sum(x^2) = 110, var = 110/10 = 11 => se1 = 1.0!
	a11 := []float64{-5, -4, -3, -2, -1, 0, 1, 2, 3, 4, 5}
	tCrit10 := 2.2281388519649385
	bConst := []float64{tCrit10, tCrit10}
	p = WelchTTest(a11, bConst)
	if !almostEqual(p, 0.05, 1e-7) {
		t.Fatalf("df=10, t=%.6f: expected p=0.05, got %.12f", tCrit10, p)
	}

	// Unequal sizes & unequal variances Welch t-test:
	// Group A (n=10, mean=19.37, var=1.449) vs Group B (n=20, mean=21.59, var=17.115684)
	// Welch t = 2.219241, Welch-Satterthwaite df = 24.496223 => exact two-tailed p = 0.035972271030
	gA := []float64{19.8, 20.4, 19.6, 17.8, 18.5, 18.9, 18.3, 18.9, 19.5, 22.0}
	gB := []float64{28.2, 26.6, 20.1, 23.3, 25.2, 22.1, 17.7, 27.6, 20.6, 13.7, 23.2, 17.5, 20.6, 18.0, 23.9, 21.6, 24.3, 20.4, 24.0, 13.2}
	pAB := WelchTTest(gA, gB)
	pBA := WelchTTest(gB, gA)
	if !almostEqual(pAB, pBA, 1e-12) {
		t.Fatalf("WelchTTest not symmetric: %v vs %v", pAB, pBA)
	}
	if !almostEqual(pAB, 0.035972271030, 1e-7) {
		t.Fatalf("expected Welch p=0.035972271030, got %.12f", pAB)
	}

	// Edge cases
	if got := WelchTTest([]float64{1}, []float64{2, 3}); got != 1.0 {
		t.Fatalf("expected p=1.0 for n1<2, got %v", got)
	}
	if got := WelchTTest([]float64{5, 5, 5}, []float64{5, 5, 5}); got != 1.0 {
		t.Fatalf("expected p=1.0 for identical constant samples, got %v", got)
	}
	if got := WelchTTest([]float64{5, 5, 5}, []float64{6, 6, 6}); got != 0.0 {
		t.Fatalf("expected p=0.0 for distinct constant samples, got %v", got)
	}
}

func TestMannWhitneyUExactAndTies(t *testing.T) {
	// Exact untied n1=3, n2=3, completely separated => U=0, p = 2 / C(6,3) = 2/20 = 0.10
	p := MannWhitneyU([]float64{1, 2, 3}, []float64{4, 5, 6})
	if !almostEqual(p, 0.10, 1e-12) {
		t.Fatalf("n=3,3 separated: expected exact p=0.10, got %.12f", p)
	}

	// Exact untied n1=4, n2=4, completely separated => U=0, p = 2 / C(8,4) = 2/70
	p = MannWhitneyU([]float64{1, 2, 3, 4}, []float64{5, 6, 7, 8})
	if !almostEqual(p, 2.0/70.0, 1e-12) {
		t.Fatalf("n=4,4 separated: expected exact p=%.12f, got %.12f", 2.0/70.0, p)
	}

	// Exact untied n1=5, n2=5, U=1 => ways(U<=1) = 2, p = 4 / C(10,5) = 4/252
	p = MannWhitneyU([]float64{1, 2, 3, 4, 6}, []float64{5, 7, 8, 9, 10})
	if !almostEqual(p, 4.0/252.0, 1e-12) {
		t.Fatalf("n=5,5 U=1: expected exact p=%.12f, got %.12f", 4.0/252.0, p)
	}

	// Symmetry
	a := []float64{10, 12, 15, 18, 20}
	b := []float64{11, 16, 17, 25, 30}
	if !almostEqual(MannWhitneyU(a, b), MannWhitneyU(b, a), 1e-12) {
		t.Fatalf("MannWhitneyU not symmetric")
	}

	// All tied => p = 1.0
	if got := MannWhitneyU([]float64{7, 7, 7, 7}, []float64{7, 7, 7, 7}); got != 1.0 {
		t.Fatalf("all ties: expected p=1.0, got %v", got)
	}

	// Tie-corrected normal approximation verification:
	// a = [1, 2, 2, 3, 3, 3], b = [4, 4, 5, 5, 6, 6] (completely separated with ties: tie sizes 2,3,2,2,2)
	// n1=6, n2=6, N=12, U=0, meanU=18
	// tieSum = (8-2) + (27-3) + (8-2) + (8-2) + (8-2) = 6 + 24 + 6 + 6 + 6 = 48
	// varU = (36/12) * (13 - 48/(12*11)) = 3 * (13 - 48/132) = 3 * 12.636363636 = 37.9090909
	// z = (18 - 0.5) / sqrt(37.9090909) = 17.5 / 6.157035886 = 2.84227676
	// p = erfc(z / sqrt(2)) ≈ 0.00447926
	pTies := MannWhitneyU([]float64{1, 2, 2, 3, 3, 3}, []float64{4, 4, 5, 5, 6, 6})
	wantTies := math.Erfc((17.5/math.Sqrt(3.0*(13.0-48.0/132.0)))/math.Sqrt2)
	if !almostEqual(pTies, wantTies, 1e-9) {
		t.Fatalf("tie-corrected MWU: expected %.12f, got %.12f", wantTies, pTies)
	}

	// Large sample (asymptotic path, n=15 each)
	bigA := make([]float64, 15)
	bigB := make([]float64, 15)
	for i := 0; i < 15; i++ {
		bigA[i] = float64(100 + i)
		bigB[i] = float64(200 + i)
	}
	if got := MannWhitneyU(bigA, bigB); got >= 0.001 {
		t.Fatalf("expected p<0.001 for well-separated n=15 samples, got %v", got)
	}

	// Empty edge case
	if got := MannWhitneyU(nil, []float64{1, 2}); got != 1.0 {
		t.Fatalf("expected p=1.0 for empty sample, got %v", got)
	}
}

func TestBootstrapCIAndCompareSamples(t *testing.T) {
	base := []float64{100, 102, 99, 101, 100, 98, 103, 100, 101, 99}
	cand := []float64{87, 89, 86, 88, 88, 87, 90, 88, 87, 86}

	// Deterministic with same seed
	lo1, hi1 := BootstrapCI(base, cand, 2000, 12345)
	lo2, hi2 := BootstrapCI(base, cand, 2000, 12345)
	if lo1 != lo2 || hi1 != hi2 {
		t.Fatalf("BootstrapCI not deterministic: (%v,%v) vs (%v,%v)", lo1, hi1, lo2, hi2)
	}
	if lo1 >= 0 || hi1 >= 0 || lo1 > -10 || hi1 < -15 {
		t.Fatalf("expected 95%% CI around -12.5%% excluding 0, got [%v, %v]", lo1, hi1)
	}

	// Zero-variance samples
	loZ, hiZ := BootstrapCI([]float64{100, 100, 100}, []float64{120, 120, 120}, 500, 7)
	if !almostEqual(loZ, 20.0, 1e-9) || !almostEqual(hiZ, 20.0, 1e-9) {
		t.Fatalf("expected [20, 20] for zero-variance shift, got [%v, %v]", loZ, hiZ)
	}

	// Empty / single-element edge cases
	loE, hiE := BootstrapCI(nil, []float64{10}, 100, 1)
	if loE != 0 || hiE != 0 {
		t.Fatalf("expected [0, 0] for empty base, got [%v, %v]", loE, hiE)
	}

	// Significant improvement via CompareSamples
	sd := CompareSamples(base, cand)
	if !sd.Significant || sd.PValue >= 0.001 || sd.CIHighPct >= 0 {
		t.Fatalf("expected significant improvement, got %+v", sd)
	}
	bs := sd.FormatBenchstat()
	if !strings.Contains(bs, "±") || !strings.Contains(bs, "p<0.001") || !strings.Contains(bs, "n=10") {
		t.Fatalf("unexpected benchstat format: %q", bs)
	}

	// Noisy overlapping samples => not significant
	noisyBase := []float64{100, 140, 85, 130, 95, 120}
	noisyCand := []float64{105, 135, 90, 125, 100, 115}
	nsd := CompareSamples(noisyBase, noisyCand)
	if nsd.Significant {
		t.Fatalf("expected non-significant for noisy overlapping samples, got %+v", nsd)
	}

	// Outlier-bearing n>=5 samples select Mann-Whitney U
	outBase := []float64{100, 101, 99, 100, 102, 100, 250} // 250 is a Tukey outlier
	outCand := []float64{80, 81, 79, 80, 82, 80, 81}
	osd := CompareSamples(outBase, outCand)
	if osd.Test != "mann-whitney" {
		t.Fatalf("expected mann-whitney test when outliers present with n>=5, got %q", osd.Test)
	}
	if len(osd.OutliersBase) != 1 || osd.OutliersBase[0] != 250 {
		t.Fatalf("expected OutliersBase=[250], got %+v", osd.OutliersBase)
	}
	if !osd.Significant {
		t.Fatalf("expected significant improvement despite outlier, got %+v", osd)
	}

	// N=1 => not significant
	s1 := CompareSamples([]float64{100}, []float64{50})
	if s1.Significant || s1.PValue != 1.0 || s1.Test != "none" {
		t.Fatalf("expected N=1 non-significant, got %+v", s1)
	}

	// Zero-variance identical vs zero-variance distinct
	sSame := CompareSamples([]float64{100, 100, 100}, []float64{100, 100, 100})
	if sSame.Significant || sSame.PValue != 1.0 || sSame.DeltaPct != 0 {
		t.Fatalf("expected zero-variance identical non-significant, got %+v", sSame)
	}
	sDiff := CompareSamples([]float64{100, 100, 100}, []float64{80, 80, 80})
	if !sDiff.Significant || sDiff.PValue != 0.0 || !almostEqual(sDiff.DeltaPct, -20.0, 1e-9) {
		t.Fatalf("expected zero-variance distinct significant, got %+v", sDiff)
	}

	// NaN/Inf resilience across all functions
	nanBase := []float64{math.NaN(), 100, 101, math.Inf(1), 99, 100}
	nanCand := []float64{math.Inf(-1), 80, 81, math.NaN(), 79, 80}
	sNan := CompareSamples(nanBase, nanCand)
	if sNan.BaseN != 4 || sNan.CandN != 4 || !sNan.Significant || math.IsNaN(sNan.PValue) || math.IsNaN(sNan.DeltaPct) {
		t.Fatalf("expected NaN/Inf filtered cleanly, got %+v", sNan)
	}

	// Large-df Welch t-test check (approaches standard normal: t=1.96 => p ≈ 0.05)
	big1 := make([]float64, 500)
	big2 := make([]float64, 500)
	for i := range big1 {
		v := float64(i%2)*2 - 1 // -1, +1 alternating => mean 0, var = 500/499 ≈ 1.002
		big1[i] = v
		big2[i] = v + 1.959964*math.Sqrt(2.0*(500.0/499.0)/500.0)
	}
	pLarge := WelchTTest(big1, big2)
	if !almostEqual(pLarge, 0.05, 0.001) {
		t.Fatalf("large-df t≈1.96: expected p≈0.05, got %.6f", pLarge)
	}
}
