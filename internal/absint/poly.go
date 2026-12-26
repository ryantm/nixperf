package absint

import (
	"fmt"
	"strings"
)

const (
	// polyMaxCoeff caps polynomial coefficients to prevent int64 overflow during
	// abstract multiplication and addition.
	polyMaxCoeff int64 = 1_000_000_000

	// DegreeExp is the DominantDegree returned for exponential costs O(2^N).
	DegreeExp = 4
)

// Poly represents a symbolic cost or size polynomial of degree at most 3:
//
//	C0 + C1*N + C2*N^2 + C3*N^3
//
// plus an exponential overflow flag IsExp representing O(2^N).
// Coefficients are non-negative and saturate at polyMaxCoeff.
type Poly struct {
	C0    int64
	C1    int64
	C2    int64
	C3    int64
	IsExp bool
}

// PolyZero returns the zero polynomial 0.
func PolyZero() Poly {
	return Poly{}
}

// PolyConst returns a constant polynomial c (clamped to >= 0).
func PolyConst(c int64) Poly {
	return Poly{C0: clampCoeff(c)}
}

// PolyN returns a linear polynomial c*N.
func PolyN(c int64) Poly {
	return Poly{C1: clampCoeff(c)}
}

// PolyN2 returns a quadratic polynomial c*N^2.
func PolyN2(c int64) Poly {
	return Poly{C2: clampCoeff(c)}
}

// PolyN3 returns a cubic polynomial c*N^3.
func PolyN3(c int64) Poly {
	return Poly{C3: clampCoeff(c)}
}

// PolyExp returns an exponential cost O(2^N).
func PolyExp() Poly {
	return Poly{IsExp: true}
}

func clampCoeff(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v > polyMaxCoeff {
		return polyMaxCoeff
	}
	return v
}

func satAdd(a, b int64) int64 {
	if a <= 0 {
		return clampCoeff(b)
	}
	if b <= 0 {
		return clampCoeff(a)
	}
	if a >= polyMaxCoeff-b {
		return polyMaxCoeff
	}
	return a + b
}

func satMul(a, b int64) int64 {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > polyMaxCoeff/b {
		return polyMaxCoeff
	}
	return a * b
}

// IsZero reports whether the polynomial is identically zero.
func (p Poly) IsZero() bool {
	return !p.IsExp && p.C0 == 0 && p.C1 == 0 && p.C2 == 0 && p.C3 == 0
}

// Add returns the sum p + q.
func (p Poly) Add(q Poly) Poly {
	return Poly{
		C0:    satAdd(p.C0, q.C0),
		C1:    satAdd(p.C1, q.C1),
		C2:    satAdd(p.C2, q.C2),
		C3:    satAdd(p.C3, q.C3),
		IsExp: p.IsExp || q.IsExp,
	}
}

// Mul returns the product p * q, folding terms of degree >= 3 into C3.
func (p Poly) Mul(q Poly) Poly {
	if p.IsZero() || q.IsZero() {
		return PolyZero()
	}
	if p.IsExp || q.IsExp {
		return Poly{
			C0:    satMul(p.C0, q.C0),
			C1:    satAdd(satMul(p.C0, q.C1), satMul(p.C1, q.C0)),
			C2:    satAdd(satMul(p.C0, q.C2), satAdd(satMul(p.C1, q.C1), satMul(p.C2, q.C0))),
			C3:    satAdd(satMul(p.C0, q.C3), satAdd(satMul(p.C1, q.C2), satAdd(satMul(p.C2, q.C1), satMul(p.C3, q.C0)))),
			IsExp: true,
		}
	}
	c0 := satMul(p.C0, q.C0)
	c1 := satAdd(satMul(p.C0, q.C1), satMul(p.C1, q.C0))
	c2 := satAdd(satMul(p.C0, q.C2), satAdd(satMul(p.C1, q.C1), satMul(p.C2, q.C0)))
	// Degree 3 and higher fold into C3 so degree never drops.
	c3 := satAdd(satMul(p.C0, q.C3), satAdd(satMul(p.C1, q.C2), satAdd(satMul(p.C2, q.C1), satMul(p.C3, q.C0))))
	c3 = satAdd(c3, satMul(p.C1, q.C3))
	c3 = satAdd(c3, satMul(p.C2, q.C2))
	c3 = satAdd(c3, satMul(p.C3, q.C1))
	c3 = satAdd(c3, satMul(p.C2, q.C3))
	c3 = satAdd(c3, satMul(p.C3, q.C2))
	c3 = satAdd(c3, satMul(p.C3, q.C3))
	return Poly{C0: c0, C1: c1, C2: c2, C3: c3}
}

// Max returns the component-wise upper bound (lattice join) of p and q.
func (p Poly) Max(q Poly) Poly {
	return Poly{
		C0:    maxInt64(p.C0, q.C0),
		C1:    maxInt64(p.C1, q.C1),
		C2:    maxInt64(p.C2, q.C2),
		C3:    maxInt64(p.C3, q.C3),
		IsExp: p.IsExp || q.IsExp,
	}
}

// DominantDegree returns the highest non-zero degree:
// 0 for O(1), 1 for O(N), 2 for O(N^2), 3 for O(N^3), and DegreeExp (4) for O(2^N).
func (p Poly) DominantDegree() int {
	if p.IsExp {
		return DegreeExp
	}
	if p.C3 > 0 {
		return 3
	}
	if p.C2 > 0 {
		return 2
	}
	if p.C1 > 0 {
		return 1
	}
	return 0
}

// BigO returns the asymptotic complexity class: "O(1)", "O(N)", "O(N^2)", "O(N^3)", or "O(2^N)".
func (p Poly) BigO() string {
	switch p.DominantDegree() {
	case DegreeExp:
		return "O(2^N)"
	case 3:
		return "O(N^3)"
	case 2:
		return "O(N^2)"
	case 1:
		return "O(N)"
	default:
		return "O(1)"
	}
}

// StrictlyGreater reports whether q is strictly larger than p in degree or leading coefficient.
func (p Poly) StrictlyGreater(q Poly) bool {
	if q.IsExp && !p.IsExp {
		return true
	}
	if p.IsExp && !q.IsExp {
		return false
	}
	if q.C3 != p.C3 {
		return q.C3 > p.C3
	}
	if q.C2 != p.C2 {
		return q.C2 > p.C2
	}
	if q.C1 != p.C1 {
		return q.C1 > p.C1
	}
	return q.C0 > p.C0
}

// Widen lifts a growing polynomial to the next symbolic bound so abstract
// iteration converges in at most 2 unfoldings.
func (p Poly) Widen(next Poly) Poly {
	joined := p.Max(next)
	if next.IsExp {
		return PolyExp()
	}
	if p.StrictlyGreater(next) {
		switch joined.DominantDegree() {
		case 0:
			// Constant grew across iterations (e.g. 0 -> 1) -> symbolic O(N).
			return joined.Max(PolyN(1))
		case 1:
			// Linear term grew -> keep linear upper bound unless super-linear.
			return joined.Max(PolyN(1))
		}
	}
	return joined
}

// String formats the polynomial in descending power order, e.g. "N^2 + 2*N + 1" or "2^N".
func (p Poly) String() string {
	var terms []string
	if p.IsExp {
		terms = append(terms, "2^N")
	}
	if p.C3 > 0 {
		terms = append(terms, formatTerm(p.C3, "N^3"))
	}
	if p.C2 > 0 {
		terms = append(terms, formatTerm(p.C2, "N^2"))
	}
	if p.C1 > 0 {
		terms = append(terms, formatTerm(p.C1, "N"))
	}
	if p.C0 > 0 || len(terms) == 0 {
		terms = append(terms, fmt.Sprintf("%d", p.C0))
	}
	return strings.Join(terms, " + ")
}

func formatTerm(c int64, sym string) string {
	if c == 1 {
		return sym
	}
	return fmt.Sprintf("%d*%s", c, sym)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
