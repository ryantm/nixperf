package buildprof

import (
	"math"
	"strings"
	"testing"
)

// Real Determinate Nix 2.35 internal-json ordering: the "Running phase: X" build-log line
// (type 101) arrives ~0.04 ms BEFORE the structured resSetPhase (type 104) for the same phase.
func TestPhaseDedupLogLineThenSetPhase(t *testing.T) {
	lines := []string{
		`2026-01-02T03:04:05.000Z @nix {"action":"start","id":1,"parent":0,"type":102}`,
		`2026-01-02T03:04:05.000Z @nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-one.drv","",1,1]}`,
		`2026-01-02T03:04:05.100Z @nix {"action":"result","id":2,"type":101,"fields":["Running phase: configurePhase"]}`,
		`2026-01-02T03:04:05.10004Z @nix {"action":"result","id":2,"type":104,"fields":["configurePhase"]}`,
		`2026-01-02T03:04:05.300Z @nix {"action":"result","id":2,"type":101,"fields":["Running phase: buildPhase"]}`,
		`2026-01-02T03:04:05.30004Z @nix {"action":"result","id":2,"type":104,"fields":["buildPhase"]}`,
		`2026-01-02T03:04:05.900Z @nix {"action":"result","id":2,"type":104,"fields":["installPhase"]}`,
		`2026-01-02T03:04:05.90004Z @nix {"action":"result","id":2,"type":101,"fields":["Running phase: installPhase"]}`,
		`2026-01-02T03:04:06.000Z @nix {"action":"stop","id":2}`,
		`2026-01-02T03:04:06.010Z @nix {"action":"stop","id":1}`,
	}
	prof, err := AnalyzeLog([]byte(strings.Join(lines, "\n")), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog: %v", err)
	}
	if len(prof.Derivations) != 1 {
		t.Fatalf("Derivations = %d, want 1", len(prof.Derivations))
	}
	phases := prof.Derivations[0].Phases
	if len(phases) != 3 {
		t.Fatalf("phases = %+v, want exactly 3 (configure/build/install) without stubs", phases)
	}
	want := map[string]float64{"configurePhase": 200, "buildPhase": 600, "installPhase": 100}
	for _, ps := range prof.PhaseBreakdown {
		if ps.Count != 1 {
			t.Errorf("phase %s Count = %d, want 1 (deduplicated)", ps.Phase, ps.Count)
		}
		if w, ok := want[ps.Phase]; ok && math.Abs(ps.TotalMs-w) > 1.0 {
			t.Errorf("phase %s TotalMs = %.3f, want ~%.0f (earliest transition kept)", ps.Phase, ps.TotalMs, w)
		}
	}
	if len(prof.PhaseBreakdown) != 3 {
		t.Errorf("PhaseBreakdown = %+v, want 3 phases", prof.PhaseBreakdown)
	}
}

// Two distinct structured setPhase events for the same phase (no log line in between) are
// not folded: dedup only merges the log-line/structured pair for one phase transition.
func TestPhaseDedupKeepsDistinctStructuredTransitions(t *testing.T) {
	lines := []string{
		`2026-01-02T03:04:05.000Z @nix {"action":"start","id":2,"parent":0,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-two.drv","",1,1]}`,
		`2026-01-02T03:04:05.100Z @nix {"action":"result","id":2,"type":104,"fields":["buildPhase"]}`,
		`2026-01-02T03:04:05.200Z @nix {"action":"result","id":2,"type":104,"fields":["checkPhase"]}`,
		`2026-01-02T03:04:05.300Z @nix {"action":"result","id":2,"type":104,"fields":["buildPhase"]}`,
		`2026-01-02T03:04:05.400Z @nix {"action":"stop","id":2}`,
	}
	prof, err := AnalyzeLog([]byte(strings.Join(lines, "\n")), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog: %v", err)
	}
	if len(prof.Derivations) != 1 || len(prof.Derivations[0].Phases) != 3 {
		t.Fatalf("want 3 phases (build/check/build), got %+v", prof.Derivations)
	}
}

func TestBRT001SuppressedForSingleDrvBuild(t *testing.T) {
	base := BuildProfile{
		WallTimeMs:       10000,
		BuildPhaseWallMs: 10000,
		MaxJobs:          20,
		AvgParallelism:   1.0,
		IdleSlotFraction: 0.95,
		CriticalPath: []CriticalNode{
			{DrvPath: "/nix/store/aaa-only.drv", Name: "only", DurationMs: 9500, ShareOfWallPct: 95.0},
		},
	}
	has := func(p *BuildProfile) bool {
		for _, a := range DetectAnomalies(p) {
			if a.Code == "BRT001" {
				return true
			}
		}
		return false
	}

	one := base
	one.TotalDrvs = 1
	if has(&one) {
		t.Errorf("BRT001 must not fire when total_drvs == 1")
	}

	oneByDerivs := base
	oneByDerivs.Derivations = []DrvExecution{{Name: "only", Kind: "build", DurationMs: 9500}}
	if has(&oneByDerivs) {
		t.Errorf("BRT001 must not fire when exactly 1 derivation was recorded")
	}

	many := base
	many.TotalDrvs = 5
	if !has(&many) {
		t.Errorf("BRT001 must still fire on multi-drv builds")
	}

	unknown := base // no drv count information at all: legacy behavior preserved
	if !has(&unknown) {
		t.Errorf("BRT001 must still fire when drv count is unknown")
	}
}
