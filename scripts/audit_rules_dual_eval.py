#!/usr/bin/env python3
"""Dual-evaluator empirical audit for nixperf auto-fixable lint rules.

Benchmarks 30+ diverse auto-fixable lint rules before vs. after `nixperf lint -fix`
on BOTH Determinate/C++ Nix (2.35+) and `iets` (0.4.1+), checking:
  1. The target rule triggers on the `before` snippet and applies a rewrite via `-fix`.
  2. Exact semantic equivalence across all 4 evaluations:
       nix(before) == nix(after) == iets(before) == iets(after)
  3. Wall-clock latency (median of N runs) and peak RSS (KiB via os.wait4) on both
     evaluators, flagging any regressions (like legacy PERF111) where an auto-fix
     makes evaluation slower or consumes significantly more memory on either evaluator.
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Any


@dataclass
class AuditCase:
    rule_id: str
    name: str
    uses_lib: bool
    setup_nix: str
    expr_nix: str
    note: str = ""


CASES: list[AuditCase] = [
    AuditCase(
        rule_id="PERF001",
        name="quadratic-list-concat",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 1200;",
        expr_nix="builtins.length (builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] xs)",
    ),
    AuditCase(
        rule_id="PERF002",
        name="quadratic-attrset-update",
        uses_lib=True,
        setup_nix='sets = builtins.genList (i: { "k${toString i}" = i; }) 3000;',
        expr_nix="builtins.length (builtins.attrNames (builtins.foldl' (acc: x: acc // x) { } sets))",
    ),
    AuditCase(
        rule_id="PERF003",
        name="quadratic-string-concat",
        uses_lib=False,
        setup_nix='strs = builtins.genList (i: "item-${toString i},") 2000;',
        expr_nix='builtins.stringLength (builtins.foldl\' (acc: x: acc + x) "" strs)',
    ),
    AuditCase(
        rule_id="PERF006",
        name="length-filter-check",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 40000;",
        expr_nix="builtins.length (builtins.filter (x: x == 5) xs) > 0",
    ),
    AuditCase(
        rule_id="PERF008",
        name="concat-lists-of-map",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 25000;",
        expr_nix="builtins.length (builtins.concatLists (builtins.map (x: [ x (x + 1) ]) xs))",
    ),
    AuditCase(
        rule_id="PERF009",
        name="attr-names-elem-lookup",
        uses_lib=False,
        setup_nix=(
            'bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 600);\n'
            '  lookupKeys = builtins.genList (i: "k${toString (i * 2)}") 300;'
        ),
        expr_nix="builtins.length (builtins.filter (k: builtins.elem k (builtins.attrNames bigSet)) lookupKeys)",
    ),
    AuditCase(
        rule_id="PERF010",
        name="map-attrs-via-list-to-attrs",
        uses_lib=False,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 6000);',
        expr_nix="builtins.foldl' builtins.add 0 (builtins.attrValues (builtins.listToAttrs (builtins.map (k: { name = k; value = bigSet.${k} + 1; }) (builtins.attrNames bigSet))))",
    ),
    AuditCase(
        rule_id="PERF011",
        name="empty-attrset-via-attrnames",
        uses_lib=False,
        setup_nix=(
            'bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 800);\n'
            "  reps = builtins.genList (i: i) 800;"
        ),
        expr_nix="builtins.length (builtins.filter (_: builtins.length (builtins.attrNames bigSet) == 0) reps)",
    ),
    AuditCase(
        rule_id="PERF012",
        name="gen-list-elem-at",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 30000;",
        expr_nix="builtins.foldl' builtins.add 0 (builtins.genList (i: (builtins.elemAt xs i) + 1) (builtins.length xs))",
    ),
    AuditCase(
        rule_id="PERF013",
        name="lazy-foldr-accumulator",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 4000;",
        expr_nix="lib.foldr (x: acc: x + acc) 0 xs",
    ),
    AuditCase(
        rule_id="PERF023",
        name="lib-flatten-over-concat",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 4000;",
        expr_nix='builtins.length (lib.flatten (builtins.map (x: [ (toString x) "tag" ]) xs))',
    ),
    AuditCase(
        rule_id="PERF028",
        name="foldl-boolean-or-and",
        uses_lib=False,
        setup_nix="flags = builtins.genList (i: i == 3) 40000;",
        expr_nix="builtins.foldl' (acc: x: acc || x) false flags",
    ),
    AuditCase(
        rule_id="PERF029",
        name="redundant-map-attr-names-get-attr",
        uses_lib=False,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 8000);',
        expr_nix="builtins.foldl' builtins.add 0 (builtins.map (k: bigSet.${k}) (builtins.attrNames bigSet))",
    ),
    AuditCase(
        rule_id="PERF030",
        name="map-attrs-to-list-unused-key",
        uses_lib=True,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 8000);',
        expr_nix="builtins.foldl' builtins.add 0 (lib.mapAttrsToList (_: v: v + 1) bigSet)",
    ),
    AuditCase(
        rule_id="PERF031",
        name="filter-attrs-remove-attrs",
        uses_lib=True,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 4000);',
        expr_nix='let res = lib.filterAttrs (k: _: k != "k0") bigSet; in builtins.length (builtins.attrNames res)',
    ),
    AuditCase(
        rule_id="PERF032",
        name="filter-attrs-intersect-attrs",
        uses_lib=True,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 4000);',
        expr_nix='let res = lib.filterAttrs (k: _: builtins.elem k [ "k0" "k2" "k4" "k6" "k8" "k10" "k12" "k14" "k16" "k18" ]) bigSet; in builtins.length (builtins.attrNames res)',
    ),
    AuditCase(
        rule_id="PERF033",
        name="attr-values-or-names-of-filter-attrs",
        uses_lib=True,
        setup_nix='bigSet = builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) 4000);',
        expr_nix="builtins.length (builtins.attrValues (lib.filterAttrs (_: v: v > 500) bigSet))",
    ),
    AuditCase(
        rule_id="PERF036",
        name="any-eq-or-all-neq-over-elem",
        uses_lib=False,
        setup_nix=(
            "xs = builtins.genList (i: i) 2000;\n"
            "  targets = builtins.genList (i: i * 10) 200;"
        ),
        expr_nix="builtins.length (builtins.filter (t: builtins.any (x: x == t) xs) targets)",
    ),
    AuditCase(
        rule_id="PERF037",
        name="elem-any-all-of-map",
        uses_lib=False,
        setup_nix=(
            "xs = builtins.genList (i: i) 40000;\n"
            "  isBig = x: x > 10;"
        ),
        expr_nix="builtins.any isBig (builtins.map (x: x * 2) xs)",
    ),
    AuditCase(
        rule_id="PERF038",
        name="chained-list-concat",
        uses_lib=False,
        setup_nix=(
            "a = builtins.genList (i: i) 80;\n"
            "  reps = builtins.genList (i: i) 600;"
        ),
        expr_nix="builtins.foldl' builtins.add 0 (builtins.map (_: builtins.length (a ++ a ++ a ++ a ++ a ++ a ++ a ++ a)) reps)",
    ),
    AuditCase(
        rule_id="PERF041",
        name="head-of-reverse-list",
        uses_lib=True,
        setup_nix=(
            "xs = builtins.genList (i: i) 1200;\n"
            "  reps = builtins.genList (i: i) 300;"
        ),
        expr_nix="builtins.foldl' builtins.add 0 (builtins.map (_: builtins.head (lib.reverseList xs)) reps)",
    ),
    AuditCase(
        rule_id="PERF043",
        name="filter-of-filter",
        uses_lib=False,
        setup_nix=(
            "xs = builtins.genList (i: i) 150000;\n"
            "  isPos = x: x > 100;"
        ),
        expr_nix="builtins.length (builtins.filter (x: x < 75000) (builtins.filter isPos xs))",
        note="1 inline lambda + 1 named predicate (reuses lambda parameter without extra wrapper call).",
    ),
    AuditCase(
        rule_id="PERF045",
        name="static-attr-path-helper",
        uses_lib=True,
        setup_nix="nested = builtins.genList (i: { a.b.c = i; }) 8000;",
        expr_nix='builtins.foldl\' builtins.add 0 (builtins.map (s: lib.attrByPath [ "a" "b" "c" ] 0 s) nested)',
    ),
    AuditCase(
        rule_id="PERF048",
        name="concat-map-singleton-or-filter",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 15000;",
        expr_nix="builtins.length (builtins.concatMap (x: lib.optional (x > 500) x) xs)",
    ),
    AuditCase(
        rule_id="PERF051",
        name="count-zero-check",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 20000;",
        expr_nix="lib.count (x: x == 5) xs > 0",
    ),
    AuditCase(
        rule_id="PERF101",
        name="sort-lambda-less-than",
        uses_lib=False,
        setup_nix="shuffled = builtins.genList (i: 15000 - i) 15000;",
        expr_nix="builtins.head (builtins.sort (a: b: a < b) shuffled)",
    ),
    AuditCase(
        rule_id="PERF103",
        name="lib-count-over-length-filter",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 30000;",
        expr_nix="lib.count (x: x > 500) xs",
    ),
    AuditCase(
        rule_id="PERF115",
        name="foldl-lambda-arith-over-builtin",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 80000;",
        expr_nix="builtins.foldl' (a: b: a + b) 0 xs",
    ),
    AuditCase(
        rule_id="PERF135",
        name="elem-of-map-over-any",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 40000;",
        expr_nix="builtins.elem 10 (builtins.map (x: x * 2) xs)",
    ),
    AuditCase(
        rule_id="PERF136",
        name="nested-filter-over-and",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 150000;",
        expr_nix="builtins.length (builtins.filter (x: x < 75000) (builtins.filter (x: x > 100) xs))",
    ),
    AuditCase(
        rule_id="PERF175",
        name="complementary-optional-pair",
        uses_lib=True,
        setup_nix="flags = builtins.genList (i: (i / 2) * 2 == i) 15000;",
        expr_nix='builtins.stringLength (builtins.concatStringsSep "" (builtins.map (c: lib.optionalString c "yes" + lib.optionalString (!c) "no") flags))',
    ),
    AuditCase(
        rule_id="PERF234",
        name="let-deforestation-fusion",
        uses_lib=False,
        setup_nix="xs = builtins.genList (i: i) 25000;",
        expr_nix="builtins.length (let ys = builtins.map (x: [ x (x + 1) ]) xs; in builtins.concatLists ys)",
    ),
    AuditCase(
        rule_id="PERF238",
        name="catamorphism-quantifier-concat-fusion",
        uses_lib=False,
        setup_nix="groups = builtins.genList (g: builtins.genList (i: g * 100 + i) 100) 400;",
        expr_nix="builtins.elem 5 (builtins.concatLists groups)",
    ),
    AuditCase(
        rule_id="PERF239",
        name="egraph-multi-step-fusion",
        uses_lib=True,
        setup_nix="xs = builtins.genList (i: i) 20000;",
        expr_nix="lib.pipe xs [ (builtins.map (y: y * 2)) lib.reverseList (builtins.filter (x: x > 5)) builtins.length ] > 0",
    ),
]


def render_nix(case: AuditCase, nixpkgs_path: Path) -> str:
    if case.uses_lib:
        # Pass `lib` via formal parameter so e-graph rules recognize `lib.*` as unshadowed,
        # and force `lib.mergeAttrsList`/`lib.flatten`/`lib.optionalString` in BOTH before
        # and after so lazy `nixpkgs/lib` submodule loading never distorts the delta.
        return (
            "({ lib }:\n"
            "  builtins.seq lib.mergeAttrsList (\n"
            "    builtins.seq lib.flatten (\n"
            "      builtins.seq lib.optionalString (\n"
            "        let\n"
            f"          {case.setup_nix}\n"
            "        in\n"
            f"        {case.expr_nix}\n"
            "      )\n"
            "    )\n"
            "  )\n"
            f") {{ lib = import {nixpkgs_path}/lib; }}\n"
        )
    return f"let\n  {case.setup_nix}\nin\n{case.expr_nix}\n"


def run_eval_once(cmd: list[str]) -> tuple[float, int, str]:
    """Run a single evaluation command and return (elapsed_ms, max_rss_kib, stdout)."""
    t0 = time.perf_counter()
    proc = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    stdout_bytes, stderr_bytes = b"", b""
    # Read stdout/stderr before wait4 via communicate? communicate() calls wait() so wait4 fails.
    # Instead read pipes directly then reap with os.wait4 to capture exact per-child ru_maxrss!
    assert proc.stdout is not None and proc.stderr is not None
    # Small JSON outputs (<10 KiB); read stderr/stdout safely with selector to avoid deadlock.
    import selectors

    sel = selectors.DefaultSelector()
    sel.register(proc.stdout, selectors.EVENT_READ)
    sel.register(proc.stderr, selectors.EVENT_READ)
    out_chunks: list[bytes] = []
    err_chunks: list[bytes] = []
    while sel.get_map():
        for key, _ in sel.select():
            chunk = os.read(key.fd, 65536)
            if not chunk:
                sel.unregister(key.fileobj)
                continue
            if key.fileobj is proc.stdout:
                out_chunks.append(chunk)
            else:
                err_chunks.append(chunk)
    sel.close()
    _, status, rusage = os.wait4(proc.pid, 0)
    elapsed_ms = (time.perf_counter() - t0) * 1000.0
    proc.returncode = os.waitstatus_to_exitcode(status)
    proc.stdout.close()
    proc.stderr.close()
    stdout_bytes = b"".join(out_chunks)
    stderr_bytes = b"".join(err_chunks)
    if proc.returncode != 0:
        raise RuntimeError(
            f"Command failed (rc={proc.returncode}): {' '.join(cmd)}\nstderr: {stderr_bytes.decode(errors='replace')}"
        )
    return elapsed_ms, int(rusage.ru_maxrss), stdout_bytes.decode().strip()


def benchmark_file(evaluator: str, nix_file: Path, runs: int) -> tuple[float, int, Any]:
    if evaluator == "nix":
        cmd = ["nix", "eval", "--impure", "--json", "-f", str(nix_file)]
    elif evaluator == "iets":
        cmd = [
            "iets",
            "eval",
            "--impure",
            "--strict",
            "--json",
            "--no-cache",
            "--workers",
            "1",
            "-f",
            str(nix_file),
        ]
    else:
        raise ValueError(f"unknown evaluator: {evaluator}")

    times: list[float] = []
    rss_vals: list[int] = []
    parsed: Any = None
    for _ in range(runs):
        ms, rss, out = run_eval_once(cmd)
        times.append(ms)
        rss_vals.append(rss)
        parsed = json.loads(out)
    return statistics.median(times), int(statistics.median(rss_vals)), parsed


def pct_delta(before: float, after: float) -> float:
    if before <= 0:
        return 0.0
    return ((after - before) / before) * 100.0


@dataclass
class AuditResult:
    rule_id: str
    name: str
    rule_fired: bool
    fix_applied: bool
    semantic_eq: bool
    nix_before_ms: float
    nix_after_ms: float
    nix_time_delta_pct: float
    nix_before_rss_kib: int
    nix_after_rss_kib: int
    nix_rss_delta_pct: float
    iets_before_ms: float
    iets_after_ms: float
    iets_time_delta_pct: float
    iets_before_rss_kib: int
    iets_after_rss_kib: int
    iets_rss_delta_pct: float
    status: str
    detail: str = ""


def audit_case(
    case: AuditCase,
    nixperf_bin: Path,
    nixpkgs_path: Path,
    runs: int,
    tmp_root: Path,
) -> AuditResult:
    case_dir = tmp_root / case.rule_id
    case_dir.mkdir(parents=True, exist_ok=True)
    before_path = case_dir / "before.nix"
    after_path = case_dir / "after.nix"

    before_src = render_nix(case, nixpkgs_path)
    before_path.write_text(before_src)
    after_path.write_text(before_src)

    # 1. Verify rule fires on before.nix
    lint_proc = subprocess.run(
        [
            str(nixperf_bin),
            "lint",
            "-enable",
            case.rule_id,
            "-format",
            "json",
            "-fail-on",
            "none",
            str(before_path),
        ],
        capture_output=True,
        text=True,
        check=True,
    )
    lint_data = json.loads(lint_proc.stdout)
    diags = lint_data.get("diagnostics") or []
    rule_fired = any(d.get("rule_id") == case.rule_id for d in diags)

    # 2. Apply --fix on after.nix
    subprocess.run(
        [
            str(nixperf_bin),
            "lint",
            "-enable",
            case.rule_id,
            "-fix",
            "-fail-on",
            "none",
            str(after_path),
        ],
        capture_output=True,
        text=True,
        check=True,
    )
    after_src = after_path.read_text()
    fix_applied = after_src != before_src

    if not rule_fired or not fix_applied:
        return AuditResult(
            rule_id=case.rule_id,
            name=case.name,
            rule_fired=rule_fired,
            fix_applied=fix_applied,
            semantic_eq=False,
            nix_before_ms=0,
            nix_after_ms=0,
            nix_time_delta_pct=0,
            nix_before_rss_kib=0,
            nix_after_rss_kib=0,
            nix_rss_delta_pct=0,
            iets_before_ms=0,
            iets_after_ms=0,
            iets_time_delta_pct=0,
            iets_before_rss_kib=0,
            iets_after_rss_kib=0,
            iets_rss_delta_pct=0,
            status="NO_FIX",
            detail=f"rule_fired={rule_fired}, fix_applied={fix_applied}",
        )

    # 3. Benchmark & verify semantic equivalence on both evaluators
    nix_b_ms, nix_b_rss, nix_b_val = benchmark_file("nix", before_path, runs)
    nix_a_ms, nix_a_rss, nix_a_val = benchmark_file("nix", after_path, runs)
    iets_b_ms, iets_b_rss, iets_b_val = benchmark_file("iets", before_path, runs)
    iets_a_ms, iets_a_rss, iets_a_val = benchmark_file("iets", after_path, runs)

    sem_eq = nix_b_val == nix_a_val == iets_b_val == iets_a_val

    nix_t_pct = pct_delta(nix_b_ms, nix_a_ms)
    nix_r_pct = pct_delta(nix_b_rss, nix_a_rss)
    iets_t_pct = pct_delta(iets_b_ms, iets_a_ms)
    iets_r_pct = pct_delta(iets_b_rss, iets_a_rss)

    # Flag significant regressions (> +8% AND > +5ms on Nix, > +15% AND > +3ms on iets, or > +15% RSS)
    reasons: list[str] = []
    if not sem_eq:
        reasons.append(
            f"SEMANTIC MISMATCH: nix({nix_b_val!r}->{nix_a_val!r}) iets({iets_b_val!r}->{iets_a_val!r})"
        )
    if nix_t_pct > 8.0 and (nix_a_ms - nix_b_ms) > 5.0:
        reasons.append(f"nix time +{nix_t_pct:.1f}% (+{nix_a_ms - nix_b_ms:.1f}ms)")
    if iets_t_pct > 15.0 and (iets_a_ms - iets_b_ms) > 3.0:
        reasons.append(f"iets time +{iets_t_pct:.1f}% (+{iets_a_ms - iets_b_ms:.1f}ms)")
    if nix_r_pct > 15.0 and (nix_a_rss - nix_b_rss) > 4096:
        reasons.append(f"nix RSS +{nix_r_pct:.1f}%")
    if iets_r_pct > 15.0 and (iets_a_rss - iets_b_rss) > 4096:
        reasons.append(f"iets RSS +{iets_r_pct:.1f}%")

    if not sem_eq:
        status = "MISMATCH"
    elif reasons:
        status = "REGRESSION"
    else:
        status = "PASS"

    return AuditResult(
        rule_id=case.rule_id,
        name=case.name,
        rule_fired=rule_fired,
        fix_applied=fix_applied,
        semantic_eq=sem_eq,
        nix_before_ms=round(nix_b_ms, 2),
        nix_after_ms=round(nix_a_ms, 2),
        nix_time_delta_pct=round(nix_t_pct, 1),
        nix_before_rss_kib=nix_b_rss,
        nix_after_rss_kib=nix_a_rss,
        nix_rss_delta_pct=round(nix_r_pct, 1),
        iets_before_ms=round(iets_b_ms, 2),
        iets_after_ms=round(iets_a_ms, 2),
        iets_time_delta_pct=round(iets_t_pct, 1),
        iets_before_rss_kib=iets_b_rss,
        iets_after_rss_kib=iets_a_rss,
        iets_rss_delta_pct=round(iets_r_pct, 1),
        status=status,
        detail="; ".join(reasons),
    )


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--nixperf",
        type=Path,
        default=None,
        help="Path to nixperf binary (builds a temporary binary if omitted).",
    )
    parser.add_argument(
        "--nixpkgs",
        type=Path,
        default=Path("/home/ryantm/p/nixpkgs"),
        help="Path to local nixpkgs checkout for lib.* test cases.",
    )
    parser.add_argument(
        "--runs",
        type=int,
        default=3,
        help="Number of evaluation runs per measurement (median reported).",
    )
    parser.add_argument(
        "--rules",
        type=str,
        default="",
        help="Optional comma-separated subset of rule IDs (e.g. PERF001,PERF238).",
    )
    parser.add_argument(
        "--json-out",
        type=Path,
        default=None,
        help="Optional path to write full JSON audit results.",
    )
    args = parser.parse_args()

    for tool in ("nix", "iets"):
        if shutil.which(tool) is None:
            print(f"ERROR: required evaluator `{tool}` not found in PATH", file=sys.stderr)
            return 2

    repo_root = Path(__file__).resolve().parent.parent
    tmp_root = Path(tempfile.mkdtemp(prefix="nixperf-dual-audit-"))
    try:
        nixperf_bin = args.nixperf
        if nixperf_bin is None:
            nixperf_bin = tmp_root / "nixperf"
            subprocess.run(
                ["go", "build", "-o", str(nixperf_bin), "./cmd/nixperf"],
                cwd=repo_root,
                check=True,
            )

        selected = CASES
        if args.rules.strip():
            wanted = {r.strip().upper() for r in args.rules.split(",") if r.strip()}
            selected = [c for c in CASES if c.rule_id in wanted]

        nix_ver = subprocess.check_output(["nix", "--version"], text=True).strip()
        iets_ver = subprocess.check_output(["iets", "--version"], text=True).strip()
        print(f"# Dual-Evaluator Lint Rule Audit ({len(selected)} rules, median of {args.runs} runs)")
        print(f"- Nix: `{nix_ver}`")
        print(f"- iets: `{iets_ver}`")
        print()
        print(
            "| Rule | Name | Eq | Nix ms (B -> A, Δ%) | Nix RSS KiB (Δ%) | iets ms (B -> A, Δ%) | iets RSS KiB (Δ%) | Status |"
        )
        print("|---|---|---|---:|---:|---:|---:|---|")

        results: list[AuditResult] = []
        for case in selected:
            res = audit_case(case, nixperf_bin, args.nixpkgs, args.runs, tmp_root)
            results.append(res)
            eq_str = "OK" if res.semantic_eq else "FAIL"
            print(
                f"| {res.rule_id} | `{res.name}` | {eq_str} "
                f"| {res.nix_before_ms:.1f} -> {res.nix_after_ms:.1f} ({res.nix_time_delta_pct:+.1f}%) "
                f"| {res.nix_before_rss_kib} -> {res.nix_after_rss_kib} ({res.nix_rss_delta_pct:+.1f}%) "
                f"| {res.iets_before_ms:.1f} -> {res.iets_after_ms:.1f} ({res.iets_time_delta_pct:+.1f}%) "
                f"| {res.iets_before_rss_kib} -> {res.iets_after_rss_kib} ({res.iets_rss_delta_pct:+.1f}%) "
                f"| {res.status}{' (' + res.detail + ')' if res.detail else ''} |"
            )

        passed = sum(1 for r in results if r.status == "PASS")
        regressions = [r for r in results if r.status == "REGRESSION"]
        mismatches = [r for r in results if r.status == "MISMATCH"]
        no_fix = [r for r in results if r.status == "NO_FIX"]

        print()
        print(
            f"Summary: {passed}/{len(results)} PASS, {len(regressions)} REGRESSION, "
            f"{len(mismatches)} MISMATCH, {len(no_fix)} NO_FIX"
        )
        if regressions:
            print("Regressions:")
            for r in regressions:
                print(f"  - {r.rule_id} ({r.name}): {r.detail}")
        if mismatches:
            print("Semantic mismatches:")
            for r in mismatches:
                print(f"  - {r.rule_id} ({r.name}): {r.detail}")

        if args.json_out is not None:
            args.json_out.write_text(
                json.dumps(
                    {
                        "nix_version": nix_ver,
                        "iets_version": iets_ver,
                        "runs": args.runs,
                        "results": [asdict(r) for r in results],
                    },
                    indent=2,
                )
                + "\n"
            )

        return 1 if (mismatches or no_fix) else 0
    finally:
        shutil.rmtree(tmp_root, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
