package fuzz

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/refactor"
	"github.com/ryantm/nixperf/internal/superopt"
)

// TestRefactorDifferential runs refactor.RefactorSource across 180+ fuzzed expressions
// covering PERF112, PERF228, PERF229 with shadowing, with, rec, comments, token boundaries,
// and empty lists; verifies parse validity, pass-2 idempotence, and 100% byte-for-byte
// identical JSON output under nix-instantiate AND iets.
func TestRefactorDifferential(t *testing.T) {
	cases := GenerateRefactorCorpus(defaultFuzzSeed+2, 180)
	useNix := hasNixInstantiate()
	useIets := hasIets()

	type refRes struct {
		tc          GeneratedCase
		changes     []refactor.Change
		afterSrc    string
		refErr      error
		parseErrs   []nixparse.ParseError
		nixParseErr string
		notIdemp    bool
		pass2Ch     []refactor.Change
		evalErrs    []string
		nixChecked  bool
		ietsChecked bool
	}

	results := make([]refRes, len(cases))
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
				r := refRes{tc: tc}

				outBytes, changes, err := refactor.RefactorSource(tc.Name+".nix", []byte(tc.Src))
				r.refErr = err
				r.changes = changes
				r.afterSrc = string(outBytes)
				if err != nil {
					results[idx] = r
					continue
				}

				if len(changes) > 0 || r.afterSrc != tc.Src {
					parsed := nixparse.ParseBytes(tc.Name+".after.nix", outBytes)
					if len(parsed.Errors) > 0 || parsed.Root == nil {
						r.parseErrs = parsed.Errors
					}
					if useNix {
						if ok, perr := parseNixInstantiate(r.afterSrc); !ok {
							r.nixParseErr = perr
						}
					}

					// Pass-2 idempotence check!
					pass2Bytes, pass2Changes, err2 := refactor.RefactorSource(tc.Name+".pass2.nix", outBytes)
					if err2 != nil || len(pass2Changes) > 0 || string(pass2Bytes) != r.afterSrc {
						r.notIdemp = true
						r.pass2Ch = pass2Changes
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

	rewritten := 0
	totalChanges := 0
	byRule := make(map[string]int)
	nixVerified := 0
	ietsVerified := 0
	failures := 0

	for _, r := range results {
		if r.refErr != nil {
			failures++
			t.Errorf("[refactor ERROR] %s: %v\n  src:\n%s", r.tc.Name, r.refErr, r.tc.Src)
			continue
		}
		if len(r.changes) > 0 {
			rewritten++
			totalChanges += len(r.changes)
			for _, c := range r.changes {
				byRule[c.RuleID]++
			}
		}
		if r.nixChecked {
			nixVerified++
		}
		if r.ietsChecked {
			ietsVerified++
		}

		if len(r.parseErrs) > 0 {
			failures++
			t.Errorf("[refactor PARSE BUG] %s (changes=%v): %v\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.changes, r.parseErrs, r.tc.Src, r.afterSrc)
		}
		if r.nixParseErr != "" {
			failures++
			t.Errorf("[refactor NIX-PARSE BUG] %s (changes=%v): %s\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.changes, r.nixParseErr, r.tc.Src, r.afterSrc)
		}
		if r.notIdemp {
			failures++
			t.Errorf("[refactor IDEMPOTENCE BUG] %s (pass1=%d pass2=%d):\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, len(r.changes), len(r.pass2Ch), r.tc.Src, r.afterSrc)
		}
		if len(r.evalErrs) > 0 {
			failures++
			t.Errorf("[refactor SOUNDNESS BUG] %s (changes=%v):\n  %s\n  BEFORE:\n%s\n  AFTER:\n%s",
				r.tc.Name, r.changes, strings.Join(r.evalErrs, "\n  "), r.tc.Src, r.afterSrc)
		}
	}

	if rewritten == 0 {
		t.Fatalf("expected refactor.RefactorSource to rewrite generated expressions, got 0")
	}

	t.Logf("Refactor differential summary: total=%d rewritten=%d total_changes=%d by_rule=%v nix_verified=%d iets_verified=%d failures=%d",
		len(cases), rewritten, totalChanges, byRule, nixVerified, ietsVerified, failures)
}

// TestSuperoptAndEGraphDifferential runs BOTH egraph.OptimizeExprForTarget (direct expression
// superoptimization) AND superopt.Run with Fix:true (AST walk + lexical shadowing + source edit
// splicing) across 180+ fuzzed expressions and all 3 cost models ("nix", "iets", "both").
func TestSuperoptAndEGraphDifferential(t *testing.T) {
	cases := GenerateSuperoptCorpus(defaultFuzzSeed+3, 180)
	useNix := hasNixInstantiate()
	useIets := hasIets()
	targets := []string{egraph.TargetNix, egraph.TargetIets, egraph.TargetBoth}

	for _, target := range targets {
		target := target
		t.Run("target_"+target, func(t *testing.T) {
			type job struct {
				idx int
				tc  GeneratedCase
			}
			type outcome struct {
				tc            GeneratedCase
				egraphImp     bool
				egraphAfter   string
				egraphRules   []string
				egraphErrs    []string
				superoptImp   bool
				superoptAfter string
				superoptRules []string
				superoptErrs  []string
				nixChecked    int
				ietsChecked   int
			}

			outcomes := make([]outcome, len(cases))
			ch := make(chan job, len(cases))
			for i, tc := range cases {
				ch <- job{idx: i, tc: tc}
			}
			close(ch)

			tmpDir := t.TempDir()
			var wg sync.WaitGroup
			workers := fuzzWorkers()
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for jb := range ch {
						tc := jb.tc
						out := outcome{tc: tc}

						// 1. Direct egraph.OptimizeNixExprWithCostModel on the body expression (or full closed expr)
						cfg := egraph.DefaultSaturateConfig()
						cfg.Target = target
						cm := egraph.CostModelForTarget(target)

						var exprToOpt string
						var wrapBody func(string) string
						if tc.NeedsArgs && strings.HasPrefix(tc.Src, stdHeader) {
							exprToOpt = strings.TrimSpace(strings.TrimPrefix(tc.Src, stdHeader))
							wrapBody = func(opt string) string { return stdHeader + opt + "\n" }
						} else {
							exprToOpt = strings.TrimSpace(tc.Src)
							wrapBody = func(opt string) string { return opt + "\n" }
						}

						parsed := nixparse.ParseBytes(tc.Name+".nix", []byte(exprToOpt))
						if len(parsed.Errors) == 0 && parsed.Root != nil {
							res, err := egraph.OptimizeNixExprWithCostModel(parsed.Root, []byte(exprToOpt), nil, cfg, cm, 3)
							if err != nil {
								out.egraphErrs = append(out.egraphErrs, fmt.Sprintf("egraph error: %v", err))
							} else if res.Improved {
								out.egraphImp = true
								out.egraphAfter = wrapBody(res.Optimized)
								for _, rf := range res.Stats.RulesFired {
									out.egraphRules = append(out.egraphRules, rf.Rule)
								}
								if useNix {
									if ok, perr := parseNixInstantiate(out.egraphAfter); !ok {
										out.egraphErrs = append(out.egraphErrs, fmt.Sprintf("nix-instantiate --parse rejected egraph output: %s", perr))
									}
								}
								if useNix || useIets {
									nOK, iOK, errs := compareBeforeAfter(tc.Src, out.egraphAfter, tc.NeedsArgs, tc.AllowErr, useNix, useIets)
									if nOK {
										out.nixChecked++
									}
									if iOK {
										out.ietsChecked++
									}
									out.egraphErrs = append(out.egraphErrs, errs...)
								}
							}
						}

						// 2. Full file-level superopt.Run (exercises superoptimizeParsedFile + shadowing + applySuperoptEdits!)
						fpath := filepath.Join(tmpDir, fmt.Sprintf("%s_%03d.nix", target, jb.idx))
						if err := os.WriteFile(fpath, []byte(tc.Src), 0o644); err == nil {
							rep, err := superopt.Run(context.Background(), superopt.Options{
								Target:      target,
								Paths:       []string{fpath},
								MinCostDrop: 15.0,
								Fix:         true,
							})
							if err != nil {
								out.superoptErrs = append(out.superoptErrs, fmt.Sprintf("superopt.Run error: %v", err))
							} else if rep != nil && rep.AppliedFixes > 0 {
								afterBytes, rerr := os.ReadFile(fpath)
								if rerr == nil && string(afterBytes) != tc.Src {
									out.superoptImp = true
									out.superoptAfter = string(afterBytes)
									for _, o := range rep.Optimizations {
										for _, rf := range o.RulesFired {
											out.superoptRules = append(out.superoptRules, rf.Rule)
										}
									}
									if useNix {
										if ok, perr := parseNixInstantiate(out.superoptAfter); !ok {
											out.superoptErrs = append(out.superoptErrs, fmt.Sprintf("nix-instantiate --parse rejected superopt file output: %s", perr))
										}
									}
									if useNix || useIets {
										nOK, iOK, errs := compareBeforeAfter(tc.Src, out.superoptAfter, tc.NeedsArgs, tc.AllowErr, useNix, useIets)
										if nOK {
											out.nixChecked++
										}
										if iOK {
											out.ietsChecked++
										}
										out.superoptErrs = append(out.superoptErrs, errs...)
									}
								}
							}
						}

						outcomes[jb.idx] = out
					}
				}()
			}
			wg.Wait()

			egraphRewrites := 0
			superoptRewrites := 0
			nixChecks := 0
			ietsChecks := 0
			ruleHist := make(map[string]int)
			failures := 0

			for _, o := range outcomes {
				if o.egraphImp {
					egraphRewrites++
				}
				if o.superoptImp {
					superoptRewrites++
				}
				nixChecks += o.nixChecked
				ietsChecks += o.ietsChecked
				for _, r := range o.egraphRules {
					ruleHist[r]++
				}
				if len(o.egraphErrs) > 0 {
					failures++
					t.Errorf("[egraph/%s SOUNDNESS BUG] %s (%s) rules=%v:\n  %s\n  BEFORE:\n%s\n  AFTER:\n%s",
						target, o.tc.Name, o.tc.Category, dedupStrings(o.egraphRules), strings.Join(o.egraphErrs, "\n  "), o.tc.Src, o.egraphAfter)
				}
				if len(o.superoptErrs) > 0 {
					failures++
					t.Errorf("[superopt/%s SOUNDNESS BUG] %s (%s) rules=%v:\n  %s\n  BEFORE:\n%s\n  AFTER:\n%s",
						target, o.tc.Name, o.tc.Category, dedupStrings(o.superoptRules), strings.Join(o.superoptErrs, "\n  "), o.tc.Src, o.superoptAfter)
				}
			}

			if egraphRewrites == 0 && superoptRewrites == 0 {
				t.Fatalf("expected egraph/superopt (%s) to optimize generated expressions, got 0", target)
			}

			t.Logf("Superopt/EGraph (%s) summary: total=%d egraph_rewrites=%d superopt_file_rewrites=%d distinct_rules=%d nix_checks=%d iets_checks=%d failures=%d",
				target, len(cases), egraphRewrites, superoptRewrites, len(ruleHist), nixChecks, ietsChecks, failures)
		})
	}
}

// TestEvaluatorParityNixVsIets evaluates a broad cross-section of generated expressions
// directly on both nix-instantiate and iets and verifies evaluator parity.
func TestEvaluatorParityNixVsIets(t *testing.T) {
	if !hasNixInstantiate() || !hasIets() {
		t.Skip("requires both nix-instantiate and iets on PATH")
	}

	var all []GeneratedCase
	all = append(all, GenerateParserCorpus(defaultFuzzSeed+10, 120)...)
	all = append(all, GenerateLintFixCorpus(defaultFuzzSeed+11, 80)...)
	all = append(all, GenerateRefactorCorpus(defaultFuzzSeed+12, 60)...)

	type parityRes struct {
		tc       GeneratedCase
		nixOut   evalOutcome
		ietsOut  evalOutcome
		mismatch bool
	}

	res := make([]parityRes, len(all))
	ch := make(chan int, len(all))
	for i := range all {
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
				tc := all[idx]
				expr := EvalHarnessExpr(tc.Src, tc.NeedsArgs)
				nOut := evalNixJSON(expr)
				iOut := evalIetsJSON(expr)
				mm := (nOut.OK != iOut.OK) || (nOut.OK && nOut.Stdout != iOut.Stdout)
				res[idx] = parityRes{tc: tc, nixOut: nOut, ietsOut: iOut, mismatch: mm}
			}
		}()
	}
	wg.Wait()

	matched := 0
	mismatches := 0
	for _, r := range res {
		if r.mismatch {
			mismatches++
			t.Errorf("[Nix vs iets parity drift] %s (%s):\n  nix (ok=%v): %s / %s\n  iets(ok=%v): %s / %s\n  src: %s",
				r.tc.Name, r.tc.Category, r.nixOut.OK, r.nixOut.Stdout, r.nixOut.Stderr, r.ietsOut.OK, r.ietsOut.Stdout, r.ietsOut.Stderr, r.tc.Src)
		} else {
			matched++
		}
	}

	t.Logf("Nix vs iets evaluator parity: total=%d matched=%d mismatches=%d (%.2f%%)",
		len(all), matched, mismatches, 100.0*float64(matched)/float64(len(all)))
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
