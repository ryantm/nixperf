package fuzz

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
)

const defaultFuzzSeed int64 = 20260401

type evalOutcome struct {
	OK     bool
	Stdout string
	Stderr string
	Code   int
}

func hasNixInstantiate() bool {
	_, err := exec.LookPath("nix-instantiate")
	return err == nil
}

func hasIets() bool {
	_, err := exec.LookPath("iets")
	return err == nil
}

func evalNixJSON(expr string) evalOutcome {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Prefix with a space so expressions starting with `-` (e.g. `-(-(-5))`) are never parsed as CLI flags.
	cmd := exec.CommandContext(ctx, "nix-instantiate", "--eval", "--strict", "--json", "--expr", " "+expr)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		code := 1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return evalOutcome{OK: false, Stdout: strings.TrimSpace(out.String()), Stderr: strings.TrimSpace(errBuf.String()), Code: code}
	}
	return evalOutcome{OK: true, Stdout: strings.TrimSpace(out.String()), Stderr: strings.TrimSpace(errBuf.String()), Code: 0}
}

func evalIetsJSON(expr string) evalOutcome {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "iets", "eval", "--strict", "--json", "--no-cache", "--expr", " "+expr)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		code := 1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return evalOutcome{OK: false, Stdout: strings.TrimSpace(out.String()), Stderr: strings.TrimSpace(errBuf.String()), Code: code}
	}
	return evalOutcome{OK: true, Stdout: strings.TrimSpace(out.String()), Stderr: strings.TrimSpace(errBuf.String()), Code: 0}
}

func parseNixInstantiate(expr string) (bool, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nix-instantiate", "--parse", "--expr", " "+expr)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return false, strings.TrimSpace(errBuf.String())
	}
	return true, ""
}

func fuzzWorkers() int {
	w := runtime.NumCPU()
	if w > 8 {
		w = 8
	}
	if w < 2 {
		w = 2
	}
	return w
}

func validateASTSpans(f *nixparse.File) error {
	srcLen := len(f.Src)
	var firstErr error
	nixparse.Walk(f.Root, func(e nixparse.Expr) bool {
		if firstErr != nil || e == nil {
			return false
		}
		sp := e.GetSpan()
		if sp.Start < 0 || sp.End < sp.Start || sp.End > srcLen {
			firstErr = fmt.Errorf("invalid span [%d, %d) for %T (src len %d)", sp.Start, sp.End, e, srcLen)
			return false
		}
		return true
	})
	return firstErr
}

// compareBeforeAfter evaluates origSrc and newSrc under both nix-instantiate and iets (if installed)
// and verifies byte-for-byte identical JSON outputs and exit-code parity.
func compareBeforeAfter(origSrc, newSrc string, needsArgs, allowErr bool, useNix, useIets bool) (nixParity bool, ietsParity bool, errs []string) {
	origExpr := EvalHarnessExpr(origSrc, needsArgs)
	newExpr := EvalHarnessExpr(newSrc, needsArgs)

	var nixOrig, nixNew, ietsOrig, ietsNew evalOutcome
	if useNix {
		nixOrig = evalNixJSON(origExpr)
		nixNew = evalNixJSON(newExpr)
		if !allowErr && !nixOrig.OK {
			errs = append(errs, fmt.Sprintf("[nix] original failed unexpectedly (code %d): %s", nixOrig.Code, nixOrig.Stderr))
		} else if nixOrig.OK != nixNew.OK {
			errs = append(errs, fmt.Sprintf("[nix] EXIT PARITY MISMATCH: orig ok=%v (code %d) vs new ok=%v (code %d)\n  orig stderr: %s\n  new  stderr: %s",
				nixOrig.OK, nixOrig.Code, nixNew.OK, nixNew.Code, nixOrig.Stderr, nixNew.Stderr))
		} else if nixOrig.OK && nixOrig.Stdout != nixNew.Stdout {
			errs = append(errs, fmt.Sprintf("[nix] SEMANTIC MISMATCH:\n  orig JSON: %s\n  new  JSON: %s", nixOrig.Stdout, nixNew.Stdout))
		} else {
			nixParity = true
		}
	}

	if useIets {
		ietsOrig = evalIetsJSON(origExpr)
		ietsNew = evalIetsJSON(newExpr)
		if !allowErr && !ietsOrig.OK {
			errs = append(errs, fmt.Sprintf("[iets] original failed unexpectedly (code %d): %s", ietsOrig.Code, ietsOrig.Stderr))
		} else if ietsOrig.OK != ietsNew.OK {
			errs = append(errs, fmt.Sprintf("[iets] EXIT PARITY MISMATCH: orig ok=%v (code %d) vs new ok=%v (code %d)\n  orig stderr: %s\n  new  stderr: %s",
				ietsOrig.OK, ietsOrig.Code, ietsNew.OK, ietsNew.Code, ietsOrig.Stderr, ietsNew.Stderr))
		} else if ietsOrig.OK && ietsOrig.Stdout != ietsNew.Stdout {
			errs = append(errs, fmt.Sprintf("[iets] SEMANTIC MISMATCH:\n  orig JSON: %s\n  new  JSON: %s", ietsOrig.Stdout, ietsNew.Stdout))
		} else {
			ietsParity = true
		}
	}

	if useNix && useIets && nixOrig.OK && ietsOrig.OK && nixOrig.Stdout != ietsOrig.Stdout {
		errs = append(errs, fmt.Sprintf("[nix-vs-iets] ORIG EVALUATOR DRIFT:\n  nix : %s\n  iets: %s", nixOrig.Stdout, ietsOrig.Stdout))
	}
	return nixParity, ietsParity, errs
}

// TestMiniLibArgsParity verifies our pure-Nix MiniLibArgs prelude evaluates identically on nix-instantiate and iets.
func TestMiniLibArgsParity(t *testing.T) {
	useNix := hasNixInstantiate()
	useIets := hasIets()
	if !useNix && !useIets {
		t.Skip("neither nix-instantiate nor iets found on PATH")
	}

	probe := EvalHarnessExpr(stdHeader+`{
		rev = lib.reverseList xs;
		uniq = lib.unique [ 1 2 1 3 2 ];
		flat = lib.flatten nested;
		merged = lib.mergeAttrsList [ attrs attrs2 ];
		filtered = lib.filterAttrs (_: v: v > 2) attrs;
		mapped = lib.mapAttrsToList (k: v: "${k}=${toString v}") attrs;
		fl = lib.foldl (a: b: a + b) 0 nums;
		fr = lib.foldr (x: a: a + x) 0 nums;
		fla = lib.foldlAttrs (a: _: v: a + v) 0 attrs;
		cnt = lib.count (x: x > 2) xs;
		rem = lib.remove 3 xs;
		rng = lib.range 0 3;
		sub = lib.subtractLists [ 2 4 ] xs;
		inter = lib.intersectLists xs ys;
		ff = lib.findFirst (x: x > 3) null xs;
		spl = lib.splitString "," csvStr;
		lo = lib.toLower "AbC";
		hi = lib.toUpper "AbC";
		ch = lib.stringToCharacters "nix";
		isp = lib.intersperse "," strs;
		ovr = lib.overrideExisting attrs attrs2;
		rup = lib.recursiveUpdate { a = { x = 1; }; } { a = { y = 2; }; };
		fa = lib.foldAttrs (i: a: [ i ] ++ a) [ ] [ { a = 1; } { a = 2; b = 3; } ];
		ga = lib.getAttrs [ "a" "c" ] attrs;
		abp = lib.attrByPath [ "a" ] 0 attrs;
		habp = lib.hasAttrByPath [ "a" ] attrs;
		gafp = lib.getAttrFromPath [ "b" ] attrs;
		sabp = lib.setAttrByPath [ "p" "q" ] 7;
	}`, true)

	var nixOut, ietsOut evalOutcome
	if useNix {
		nixOut = evalNixJSON(probe)
		if !nixOut.OK {
			t.Fatalf("MiniLibArgs failed on nix-instantiate: %s", nixOut.Stderr)
		}
	}
	if useIets {
		ietsOut = evalIetsJSON(probe)
		if !ietsOut.OK {
			t.Fatalf("MiniLibArgs failed on iets: %s", ietsOut.Stderr)
		}
	}
	if useNix && useIets && nixOut.Stdout != ietsOut.Stdout {
		t.Fatalf("MiniLibArgs Nix vs iets mismatch:\n  nix : %s\n  iets: %s", nixOut.Stdout, ietsOut.Stdout)
	}
}

// TestParserDifferential compares nixparse.ParseBytes against live `nix-instantiate --parse`
// across 350+ generated and mutated Nix expressions, verifying acceptance and AST span validity.
func TestParserDifferential(t *testing.T) {
	cases := GenerateParserCorpus(defaultFuzzSeed, 360)
	useNix := hasNixInstantiate()
	useIets := hasIets()

	type result struct {
		tc         GeneratedCase
		nixValid   bool
		nixErr     string
		parseErrs  []nixparse.ParseError
		spanErr    error
		nilRoot    bool
		evalErr    string
		parityDone bool
	}

	results := make([]result, len(cases))
	ch := make(chan int, len(cases))
	for i := range cases {
		ch <- i
	}
	close(ch)

	var wg sync.WaitGroup
	workers := fuzzWorkers()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				tc := cases[idx]
				r := result{tc: tc}

				f := nixparse.ParseBytes(tc.Name+".nix", []byte(tc.Src))
				r.parseErrs = f.Errors
				r.nilRoot = f.Root == nil
				if f.Root != nil {
					r.spanErr = validateASTSpans(f)
				}

				if useNix {
					r.nixValid, r.nixErr = parseNixInstantiate(tc.Src)
				}
				// Spot-check live evaluator parity on every 6th expression
				if useNix && useIets && idx%6 == 0 {
					nOut := evalNixJSON(tc.Src)
					iOut := evalIetsJSON(tc.Src)
					r.parityDone = true
					if nOut.OK != iOut.OK || (nOut.OK && nOut.Stdout != iOut.Stdout) {
						r.evalErr = fmt.Sprintf("nix(ok=%v): %s | iets(ok=%v): %s", nOut.OK, nOut.Stdout, iOut.OK, iOut.Stdout)
					}
				}
				results[idx] = r
			}
		}()
	}
	wg.Wait()

	nixChecked := 0
	evalParityChecked := 0
	failures := 0
	for _, r := range results {
		if useNix {
			nixChecked++
			if !r.nixValid {
				t.Errorf("generator produced invalid Nix for %s (%s): %s\n  src: %s", r.tc.Name, r.tc.Category, r.nixErr, r.tc.Src)
				failures++
				continue
			}
		}
		if len(r.parseErrs) > 0 || r.nilRoot {
			t.Errorf("[nixparse BUG] rejected valid Nix %s (%s): errs=%v nilRoot=%v\n  src: %s",
				r.tc.Name, r.tc.Category, r.parseErrs, r.nilRoot, r.tc.Src)
			failures++
		}
		if r.spanErr != nil {
			t.Errorf("[nixparse SPAN BUG] %s (%s): %v\n  src: %s", r.tc.Name, r.tc.Category, r.spanErr, r.tc.Src)
			failures++
		}
		if r.parityDone {
			evalParityChecked++
			if r.evalErr != "" {
				t.Errorf("[eval-parity] %s: %s\n  src: %s", r.tc.Name, r.evalErr, r.tc.Src)
			}
		}
	}

	t.Logf("Parser differential summary: total=%d nix_parse_checked=%d eval_parity_checked=%d failures=%d (nix=%v iets=%v)",
		len(cases), nixChecked, evalParityChecked, failures, useNix, useIets)
}

// TestLintAutoFixDifferential runs lint.AnalyzeFile + lint.ApplyFixes / ApplyFixesConverge
// across 250+ targeted & mutated valid Nix expressions and verifies:
//   - syntactic validity (nixparse + nix-instantiate --parse)
//   - pass-2 idempotence after convergence
//   - 100% byte-for-byte identical JSON output under nix-instantiate AND iets!
func TestLintAutoFixDifferential(t *testing.T) {
	cases := GenerateLintFixCorpus(defaultFuzzSeed+1, 260)
	useNix := hasNixInstantiate()
	useIets := hasIets()

	type lintRes struct {
		tc           GeneratedCase
		origDiags    []lint.Diagnostic
		firedRules   []string
		applied      int
		afterSrc     string
		parseErrs    []nixparse.ParseError
		nixParseErr  string
		notIdemp     bool
		idempApplied int
		evalErrs     []string
		nixChecked   bool
		ietsChecked  bool
	}

	results := make([]lintRes, len(cases))
	ch := make(chan int, len(cases))
	for i := range cases {
		ch <- i
	}
	close(ch)

	opts := lint.Options{}
	var wg sync.WaitGroup
	workers := fuzzWorkers()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range ch {
				tc := cases[idx]
				r := lintRes{tc: tc}

				srcBytes := []byte(tc.Src)
				parsed := nixparse.ParseBytes(tc.Name+".nix", srcBytes)
				if len(parsed.Errors) > 0 || parsed.Root == nil {
					r.parseErrs = parsed.Errors
					results[idx] = r
					continue
				}

				diags := lint.AnalyzeFile(parsed, opts)
				r.origDiags = diags
				seenRule := make(map[string]bool)
				for _, d := range diags {
					if d.Fix != nil && d.Fix.Safe && len(d.Fix.Edits) > 0 && !seenRule[d.RuleID] {
						seenRule[d.RuleID] = true
						r.firedRules = append(r.firedRules, d.RuleID)
					}
				}
				sort.Strings(r.firedRules)

				// Test single-pass ApplyFixes AND converged ApplyFixesConverge.
				pass1Src, pass1Applied, _ := lint.ApplyFixes(srcBytes, diags, false)
				convSrc, _, convApplied, _ := lint.ApplyFixesConverge(tc.Name+".nix", srcBytes, diags, opts, false, 5)
				r.applied = convApplied
				r.afterSrc = string(convSrc)

				if pass1Applied > 0 {
					p1 := nixparse.ParseBytes(tc.Name+".p1.nix", pass1Src)
					if len(p1.Errors) > 0 || p1.Root == nil {
						r.parseErrs = append(r.parseErrs, p1.Errors...)
					}
				}

				if convApplied > 0 {
					afterParsed := nixparse.ParseBytes(tc.Name+".after.nix", convSrc)
					if len(afterParsed.Errors) > 0 || afterParsed.Root == nil {
						r.parseErrs = append(r.parseErrs, afterParsed.Errors...)
					} else {
						// Verify idempotence after convergence: a fresh ApplyFixes must apply 0 changes!
						afterDiags := lint.AnalyzeFile(afterParsed, opts)
						againSrc, againApplied, _ := lint.ApplyFixes(convSrc, afterDiags, false)
						if againApplied > 0 && string(againSrc) != string(convSrc) {
							r.notIdemp = true
							r.idempApplied = againApplied
						}
					}

					if useNix {
						if ok, perr := parseNixInstantiate(r.afterSrc); !ok {
							r.nixParseErr = perr
						}
					}
					if useNix || useIets {
						nixOK, ietsOK, errs := compareBeforeAfter(tc.Src, r.afterSrc, tc.NeedsArgs, tc.AllowErr, useNix, useIets)
						r.nixChecked = nixOK
						r.ietsChecked = ietsOK
						r.evalErrs = errs
					}
				}

				results[idx] = r
			}
		}()
	}
	wg.Wait()

	rewrittenCount := 0
	totalApplied := 0
	nixVerified := 0
	ietsVerified := 0
	ruleCounts := make(map[string]int)
	failures := 0

	for _, r := range results {
		if r.applied > 0 {
			rewrittenCount++
			totalApplied += r.applied
		}
		for _, rid := range r.firedRules {
			ruleCounts[rid]++
		}
		if r.nixChecked {
			nixVerified++
		}
		if r.ietsChecked {
			ietsVerified++
		}

		if len(r.parseErrs) > 0 {
			failures++
			t.Errorf("[lint-fix PARSE BUG] %s (rules=%v): parse errors after fix: %v\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.firedRules, r.parseErrs, r.tc.Src, r.afterSrc)
		}
		if r.nixParseErr != "" {
			failures++
			t.Errorf("[lint-fix NIX-PARSE BUG] %s (rules=%v): nix-instantiate --parse rejected output: %s\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.firedRules, r.nixParseErr, r.tc.Src, r.afterSrc)
		}
		if r.notIdemp {
			failures++
			t.Errorf("[lint-fix IDEMPOTENCE BUG] %s (rules=%v): second pass still applied %d edits after convergence\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.firedRules, r.idempApplied, r.tc.Src, r.afterSrc)
		}
		if len(r.evalErrs) > 0 {
			failures++
			t.Errorf("[lint-fix SOUNDNESS BUG] %s (rules=%v):\n  %s\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.firedRules, strings.Join(r.evalErrs, "\n  "), r.tc.Src, r.afterSrc)
		}
	}

	if rewrittenCount == 0 {
		t.Fatalf("expected lint auto-fixer to rewrite generated expressions, got 0")
	}

	t.Logf("Lint auto-fix differential summary: total=%d rewritten=%d total_fixes_applied=%d distinct_rules_fired=%d nix_verified=%d iets_verified=%d failures=%d",
		len(cases), rewrittenCount, totalApplied, len(ruleCounts), nixVerified, ietsVerified, failures)
}
