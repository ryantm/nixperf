package complexity

import (
	"fmt"
	"math"
)

// ComplexityFit holds the statistically fitted asymptotic complexity model for a single metric or function.
type ComplexityFit struct {
	BigO          string    `json:"big_o"`           // e.g. "O(1)", "O(log N)", "O(N)", "O(N log N)", "O(N^2)", "O(N^3)", "O(b^N)"
	Superlinear   bool      `json:"superlinear"`     // true if >= O(N^1.5) or exponential
	Exponent      float64   `json:"exponent"`        // log-log OLS slope alpha in c * N^alpha
	TailExponent  float64   `json:"tail_exponent"`   // local exponent between the two largest N points
	Coeff         float64   `json:"coeff"`           // c in c * N^alpha
	R2            float64   `json:"r2"`              // goodness-of-fit R^2 in log space
	ExpBase       float64   `json:"exp_base,omitempty"` // b in c * b^N if exponential
	Predicted1K   float64   `json:"predicted_1k"`    // extrapolated count at N=1,000
	Predicted10K  float64   `json:"predicted_10k"`   // extrapolated count at N=10,000
	Samples       []float64 `json:"samples"`         // observed values aligned with Sizes
}

// FitComplexity fits O(1), O(log N), O(N), O(N log N), O(N^2), O(N^3), and O(b^N)
// models against exact Nix counter observations (sizes[i], values[i]).
func FitComplexity(sizes []int, values []float64) ComplexityFit {
	fit := ComplexityFit{
		BigO:    "O(1)",
		Samples: append([]float64(nil), values...),
	}
	if len(sizes) < 2 || len(sizes) != len(values) {
		return fit
	}

	// Collect positive points for log-space regression.
	var xs, ys, logX, logY []float64
	minV, maxV := math.Inf(1), math.Inf(-1)
	for i, v := range values {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
		if sizes[i] > 0 && v > 0 {
			n := float64(sizes[i])
			xs = append(xs, n)
			ys = append(ys, v)
			logX = append(logX, math.Log(n))
			logY = append(logY, math.Log(v))
		}
	}

	if maxV <= 0 {
		return fit
	}
	// Constant check: negligible variation across sizes.
	if maxV-minV <= 2.0 || (maxV > 0 && (maxV-minV)/maxV < 0.03) {
		fit.BigO = "O(1)"
		fit.Coeff = maxV
		fit.R2 = 1.0
		fit.Predicted1K = maxV
		fit.Predicted10K = maxV
		return fit
	}
	if len(xs) < 2 {
		return fit
	}

	// 1. Power-law fit: ln(y) = a + alpha * ln(n)
	alpha, intercept, r2Pow, rssPow := ols(logX, logY)
	coeff := math.Exp(intercept)

	// Tail exponent from the two largest positive samples (removes small-N additive offset bias!).
	k := len(xs)
	tailExp := (logY[k-1] - logY[k-2]) / math.Max(1e-9, logX[k-1]-logX[k-2])

	fit.Exponent = round2(alpha)
	fit.TailExponent = round2(tailExp)
	fit.Coeff = coeff
	fit.R2 = round4(r2Pow)

	// 2. Exponential fit: ln(y) = a + beta * n
	beta, expIntercept, r2Exp, rssExp := ols(xs, logY)
	if len(xs) >= 3 && beta > 0.01 && tailExp > 3.2 && r2Exp > 0.97 && rssExp < 0.45*rssPow {
		base := math.Exp(beta)
		fit.BigO = fmt.Sprintf("O(%.2f^N)", base)
		fit.Superlinear = true
		fit.ExpBase = round4(base)
		fit.R2 = round4(r2Exp)
		fit.Predicted1K = safeExpPred(expIntercept, beta, 1000)
		fit.Predicted10K = safeExpPred(expIntercept, beta, 10000)
		return fit
	}

	// Effective asymptotic exponent: blend tail exponent when additive constant biases small N,
	// while avoiding upward spikes from noisy timing.
	effExp := alpha
	if tailExp > alpha && tailExp-alpha <= 0.65 {
		effExp = 0.4*alpha + 0.6*tailExp
	} else if tailExp < alpha && alpha-tailExp <= 0.5 {
		effExp = 0.5*alpha + 0.5*tailExp
	}

	// 3. Classify canonical complexity class with template RSS tie-breaking for O(N) vs O(N log N) vs O(N^2).
	switch {
	case effExp < 0.15:
		fit.BigO = "O(1)"
	case effExp < 0.65:
		rssLog := templateNormRSS(xs, ys, func(n float64) float64 { return math.Log2(math.Max(2, n)) })
		rssSqrt := templateNormRSS(xs, ys, func(n float64) float64 { return math.Sqrt(n) })
		if rssLog <= rssSqrt {
			fit.BigO = "O(log N)"
		} else {
			fit.BigO = "O(sqrt N)"
		}
	case effExp < 1.45:
		rssN := templateNormRSS(xs, ys, func(n float64) float64 { return n })
		rssNLogN := templateNormRSS(xs, ys, func(n float64) float64 { return n * math.Log2(math.Max(2, n)) })
		rssN2 := templateNormRSS(xs, ys, func(n float64) float64 { return n * n })
		if effExp >= 1.10 && rssNLogN < rssN*0.85 && rssNLogN < rssN2 {
			fit.BigO = "O(N log N)"
		} else if effExp >= 1.32 && rssN2 < rssNLogN*0.6 {
			fit.BigO = "O(N^2)"
			fit.Superlinear = true
		} else {
			fit.BigO = "O(N)"
		}
	case effExp < 1.65:
		rssNLogN := templateNormRSS(xs, ys, func(n float64) float64 { return n * math.Log2(math.Max(2, n)) })
		rssN2 := templateNormRSS(xs, ys, func(n float64) float64 { return n * n })
		if rssN2 < rssNLogN {
			fit.BigO = "O(N^2)"
			fit.Superlinear = true
		} else {
			fit.BigO = fmt.Sprintf("O(N^%.2f)", effExp)
			fit.Superlinear = true
		}
	case effExp < 2.45:
		fit.BigO = "O(N^2)"
		fit.Superlinear = true
	case effExp < 3.45:
		fit.BigO = "O(N^3)"
		fit.Superlinear = true
	default:
		fit.BigO = fmt.Sprintf("O(N^%.1f)", effExp)
		fit.Superlinear = true
	}

	// Extrapolate using tail-calibrated power law anchored at the largest observed point.
	anchorN := xs[k-1]
	anchorY := ys[k-1]
	predExp := math.Max(0, effExp)
	fit.Predicted1K = anchorY * math.Pow(1000.0/anchorN, predExp)
	fit.Predicted10K = anchorY * math.Pow(10000.0/anchorN, predExp)
	return fit
}

// ols computes ordinary least squares y = intercept + slope*x, returning (slope, intercept, R2, RSS).
func ols(xs, ys []float64) (slope, intercept, r2, rss float64) {
	n := float64(len(xs))
	if n < 2 {
		return 0, 0, 0, 0
	}
	var sumX, sumY float64
	for i := range xs {
		sumX += xs[i]
		sumY += ys[i]
	}
	meanX, meanY := sumX/n, sumY/n

	var num, den float64
	for i := range xs {
		dx := xs[i] - meanX
		dy := ys[i] - meanY
		num += dx * dy
		den += dx * dx
	}
	if den < 1e-12 {
		return 0, meanY, 0, 0
	}
	slope = num / den
	intercept = meanY - slope*meanX

	var tss float64
	for i := range xs {
		pred := intercept + slope*xs[i]
		err := ys[i] - pred
		rss += err * err
		dy := ys[i] - meanY
		tss += dy * dy
	}
	if tss < 1e-12 {
		r2 = 1.0
	} else {
		r2 = 1.0 - rss/tss
	}
	return slope, intercept, r2, rss
}

// templateNormRSS fits y ≈ a + b*f(n) (with b >= 0) and returns normalized relative residual error.
func templateNormRSS(xs, ys []float64, f func(float64) float64) float64 {
	fx := make([]float64, len(xs))
	for i, x := range xs {
		fx[i] = f(x)
	}
	slope, intercept, _, _ := ols(fx, ys)
	if slope < 0 {
		return math.Inf(1)
	}
	var errSum float64
	for i := range xs {
		pred := intercept + slope*fx[i]
		rel := (ys[i] - pred) / math.Max(1.0, ys[i])
		errSum += rel * rel
	}
	return errSum / float64(len(xs))
}

func safeExpPred(intercept, beta, n float64) float64 {
	exp := intercept + beta*n
	if exp > 300 {
		return math.Inf(1)
	}
	return math.Exp(exp)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
