#!/usr/bin/env python3
"""Real-world ecosystem hunt & throughput benchmarks for nixperf.

Builds nixperf to /tmp/nixperf-bench, executes:
  1. nixperf lint throughput across all /home/ryantm/p/nixpkgs files (median of 3)
  2. nixperf graph on /home/ryantm/p/nixfiles
  3. nixperf complexity -hunt on nixpkgs/lib/{lists,strings,attrsets}.nix (nix & iets)
  4. nixperf duel on real nixpkgs/lib workloads (nix 2.35 vs iets 0.4.1)
  5. nixperf superopt on /home/ryantm/p/nixpkgs/lib (-target nix vs -target iets)

Cleans up /tmp/nixperf-bench on exit and writes benchmarks/ecosystem_results.json.
"""

from __future__ import annotations

import argparse
import collections
import json
import os
import platform
import statistics
import subprocess
import sys
import time
from pathlib import Path
from typing import Any

REPO_ROOT = Path("/home/ryantm/p/nixperf")
NIXPKGS_ROOT = Path("/home/ryantm/p/nixpkgs")
NIXFILES_ROOT = Path("/home/ryantm/p/nixfiles")
BENCH_BIN = Path("/tmp/nixperf-bench")


def run_cmd_json(cmd: list[str], cwd: Path | None = None, timeout: int = 300) -> tuple[dict[str, Any], float]:
    t0 = time.perf_counter()
    p = subprocess.run(
        cmd,
        cwd=str(cwd) if cwd else None,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        timeout=timeout,
    )
    wall_ms = (time.perf_counter() - t0) * 1000.0
    if p.returncode != 0:
        raise RuntimeError(
            f"Command failed (rc={p.returncode}): {' '.join(cmd)}\nSTDERR: {p.stderr[:1000]}\nSTDOUT: {p.stdout[:500]}"
        )
    try:
        data = json.loads(p.stdout)
    except json.JSONDecodeError as e:
        raise RuntimeError(
            f"Invalid JSON from {' '.join(cmd)}: {e}\nSTDOUT[:500]: {p.stdout[:500]}\nSTDERR[:500]: {p.stderr[:500]}"
        ) from e
    return data, wall_ms


def bench_lint_nixpkgs(runs: int) -> dict[str, Any]:
    print(f"\n[1/5] nixperf lint throughput on {NIXPKGS_ROOT} ({runs} runs)...", flush=True)
    run_metrics: list[dict[str, Any]] = []
    last_data: dict[str, Any] = {}
    for i in range(runs):
        data, wall_ms = run_cmd_json(
            [str(BENCH_BIN), "lint", "-format", "json", "-fail-on", "none", str(NIXPKGS_ROOT)],
            timeout=180,
        )
        last_data = data
        files = int(data.get("files_scanned", 0))
        nbytes = int(data.get("bytes_scanned", 0))
        parse_errs = int(data.get("parse_errors", 0))
        # Go internal duration_ms if reported, plus external wall_ms
        internal_ms = float(data.get("duration_ms", wall_ms))
        dur_s = internal_ms / 1000.0 if internal_ms > 0 else wall_ms / 1000.0
        wall_s = wall_ms / 1000.0
        mib = nbytes / (1024.0 * 1024.0)
        m = {
            "run": i + 1,
            "files_scanned": files,
            "bytes_scanned": nbytes,
            "mib_scanned": round(mib, 2),
            "parse_errors": parse_errs,
            "internal_duration_ms": round(internal_ms, 2),
            "wall_ms": round(wall_ms, 2),
            "internal_files_per_sec": round(files / dur_s, 1) if dur_s > 0 else 0.0,
            "internal_mib_per_sec": round(mib / dur_s, 2) if dur_s > 0 else 0.0,
            "wall_files_per_sec": round(files / wall_s, 1) if wall_s > 0 else 0.0,
            "wall_mib_per_sec": round(mib / wall_s, 2) if wall_s > 0 else 0.0,
            "total_diagnostics": len(data.get("diagnostics", [])),
        }
        run_metrics.append(m)
        print(
            f"  run {i+1}: {files} files ({mib:.1f} MiB), {parse_errs} parse_errors, "
            f"internal={internal_ms:.0f}ms ({m['internal_files_per_sec']:.0f} files/s, {m['internal_mib_per_sec']:.1f} MiB/s), "
            f"wall={wall_ms:.0f}ms, findings={m['total_diagnostics']}",
            flush=True,
        )

    diags = last_data.get("diagnostics") or []
    by_sev = collections.Counter(d.get("severity", "unknown") for d in diags)
    by_rule = collections.Counter(d.get("rule_id", "unknown") for d in diags)
    span_counts = collections.Counter(
        (d.get("file"), d.get("span", {}).get("start"), d.get("span", {}).get("end"))
        for d in diags
    )
    same_span_overlaps = sum(1 for c in span_counts.values() if c >= 2)

    med_int_ms = round(statistics.median([r["internal_duration_ms"] for r in run_metrics]), 2)
    med_wall_ms = round(statistics.median([r["wall_ms"] for r in run_metrics]), 2)
    files = run_metrics[0]["files_scanned"]
    nbytes = run_metrics[0]["bytes_scanned"]
    mib = nbytes / (1024.0 * 1024.0)

    return {
        "target": str(NIXPKGS_ROOT),
        "runs": run_metrics,
        "files_scanned": files,
        "bytes_scanned": nbytes,
        "mib_scanned": round(mib, 2),
        "parse_errors": run_metrics[0]["parse_errors"],
        "median_internal_ms": med_int_ms,
        "median_wall_ms": med_wall_ms,
        "median_internal_files_per_sec": round(files / (med_int_ms / 1000.0), 1),
        "median_internal_mib_per_sec": round(mib / (med_int_ms / 1000.0), 2),
        "median_wall_files_per_sec": round(files / (med_wall_ms / 1000.0), 1),
        "median_wall_mib_per_sec": round(mib / (med_wall_ms / 1000.0), 2),
        "total_diagnostics": len(diags),
        "same_span_overlaps": same_span_overlaps,
        "by_severity": dict(by_sev),
        "top_15_rules": [{"rule_id": r, "count": c} for r, c in by_rule.most_common(15)],
    }


def bench_graph_nixfiles() -> dict[str, Any]:
    print(f"\n[2/5] nixperf graph on {NIXFILES_ROOT}...", flush=True)
    data, wall_ms = run_cmd_json(
        [str(BENCH_BIN), "graph", "-format", "json", str(NIXFILES_ROOT)],
        timeout=120,
    )
    print(
        f"  wall={wall_ms:.1f}ms, keys={list(data.keys())[:10]}",
        flush=True,
    )
    return {
        "target": str(NIXFILES_ROOT),
        "wall_ms": round(wall_ms, 2),
        "report": data,
    }


def bench_complexity_hunt() -> dict[str, Any]:
    print("\n[3/5] nixperf complexity -hunt on nixpkgs/lib/{lists,strings,attrsets}.nix (nix & iets)...", flush=True)
    files = ["lists.nix", "strings.nix", "attrsets.nix"]
    evaluators = ["nix", "iets"]
    out: dict[str, Any] = {}
    for fname in files:
        fpath = NIXPKGS_ROOT / "lib" / fname
        out[fname] = {}
        for ev in evaluators:
            print(f"  hunting {fname} with evaluator={ev}...", flush=True)
            data, wall_ms = run_cmd_json(
                [
                    str(BENCH_BIN),
                    "complexity",
                    "-hunt",
                    "-evaluator",
                    ev,
                    "-sizes",
                    "20,40,80,160",
                    "-top",
                    "50",
                    "-format",
                    "json",
                    "-file",
                    str(fpath),
                ],
                timeout=300,
            )
            # Strip huge nested per-run point details if needed while keeping all findings
            super_summary = []
            for f in (data.get("superlinear") or []):
                fit = f.get("dominant_fit") or {}
                super_summary.append(
                    {
                        "name": f.get("name"),
                        "line": f.get("line"),
                        "params": f.get("params") or [],
                        "harness": f.get("harness"),
                        "overall_big_o": f.get("overall_big_o"),
                        "dominant_metric": f.get("dominant_metric"),
                        "exponent": round(float(fit.get("exponent", 0.0)), 3),
                        "tail_exponent": round(float(fit.get("tail_exponent", 0.0)), 3),
                        "r2": round(float(fit.get("r2", 0.0)), 4),
                        "samples": fit.get("samples") or [],
                        "predicted_1k": round(float(fit.get("predicted_1k", 0.0)), 1),
                        "duration_ms": round(float(f.get("duration_ms", 0.0)), 1),
                    }
                )
            linear_names = [f.get("name") for f in (data.get("linear_baselines") or [])]
            out[fname][ev] = {
                "wall_ms": round(wall_ms, 1),
                "total_exported": data.get("total_exported", 0),
                "tested_count": data.get("tested_count", 0),
                "skipped_count": data.get("skipped_count", 0),
                "superlinear_count": data.get("superlinear_count", 0),
                "superlinear": super_summary,
                "linear_count": len(linear_names),
                "linear_sample": linear_names[:20],
            }
            print(
                f"    {fname} ({ev}): exported={data.get('total_exported')}, "
                f"tested={data.get('tested_count')}, superlinear={data.get('superlinear_count')}, "
                f"wall={wall_ms/1000.0:.1f}s -> {[s['name'] for s in super_summary[:8]]}",
                flush=True,
            )
    return out


def bench_duels(runs: int) -> list[dict[str, Any]]:
    print(f"\n[4/5] nixperf duel on real nixpkgs/lib workloads ({runs} runs each)...", flush=True)
    workloads = [
        {
            "id": "nixpkgs_lib_import_attrnames",
            "title": "Import nixpkgs/lib + enumerate top-level exports",
            "expr": "builtins.length (builtins.attrNames (import /home/ryantm/p/nixpkgs/lib))",
        },
        {
            "id": "nixpkgs_evalmodules_200",
            "title": "lib.evalModules with 200 modules & typed int options",
            "expr": 'let lib = import /home/ryantm/p/nixpkgs/lib; mods = builtins.genList (i: { lib, ... }: { options."opt${toString i}" = lib.mkOption { type = lib.types.int; default = 0; }; config."opt${toString i}" = i * 2; }) 200; res = lib.evalModules { modules = mods; }; in builtins.foldl\' (a: b: a + b) 0 (builtins.attrValues res.config)',
        },
        {
            "id": "nixpkgs_lists_unique_2500",
            "title": "lib.unique on 2,500 strings (real O(N^2) nixpkgs/lib/lists.nix)",
            "expr": 'let lib = import /home/ryantm/p/nixpkgs/lib; xs = builtins.genList (i: "k${toString (i - (i / 1250) * 1250)}") 2500; in builtins.length (lib.unique xs)',
        },
        {
            "id": "nixpkgs_attrsets_recursive_update",
            "title": "lib.recursiveUpdate on 2 nested 30x40 attrsets (2,400 leaves)",
            "expr": 'let lib = import /home/ryantm/p/nixpkgs/lib; mk = off: builtins.listToAttrs (builtins.genList (i: { name = "g${toString i}"; value = builtins.listToAttrs (builtins.genList (j: { name = "k${toString (j + off)}"; value = i * 100 + j; }) 40); }) 30); merged = lib.recursiveUpdate (mk 0) (mk 20); in builtins.length (builtins.concatLists (builtins.map builtins.attrNames (builtins.attrValues merged)))',
        },
        {
            "id": "nixpkgs_strings_concatmap_30k",
            "title": "lib.concatMapStringsSep over 30,000 items",
            "expr": 'let lib = import /home/ryantm/p/nixpkgs/lib; xs = builtins.genList (i: i) 30000; in builtins.stringLength (lib.concatMapStringsSep "\\n" (i: "entry-${toString i}=${toString (i * 2)}") xs)',
        },
        {
            "id": "nixpkgs_versions_sort_2500",
            "title": "builtins.sort lib.versionOlder on 2,500 semver strings",
            "expr": 'let lib = import /home/ryantm/p/nixpkgs/lib; vs = builtins.genList (i: "${toString (2500 - i)}.${toString (i - (i / 17) * 17)}.${toString (i - (i / 5) * 5)}") 2500; in builtins.head (builtins.sort lib.versionOlder vs)',
        },
    ]

    results: list[dict[str, Any]] = []
    for w in workloads:
        print(f"  duel: {w['id']}...", flush=True)
        data, wall_ms = run_cmd_json(
            [
                str(BENCH_BIN),
                "duel",
                "-runs",
                str(runs),
                "-impure",
                "-format",
                "json",
                "-expr",
                w["expr"],
            ],
            timeout=180,
        )
        nix_p = data.get("nix_profile") or {}
        iets_p = data.get("iets_profile") or {}
        nix_proc = nix_p.get("process") or {}
        iets_proc = iets_p.get("process") or {}
        arena_gc = data.get("arena_vs_gc") or {}
        tc_diff = data.get("thunk_call_diff") or {}
        entry = {
            "id": w["id"],
            "title": w["title"],
            "duel_wall_ms": round(wall_ms, 1),
            "output_equivalent": data.get("output_equivalent"),
            "output_note": data.get("output_note"),
            "winner": data.get("winner"),
            "speedup_factor": round(float(data.get("speedup_factor") or 0.0), 2),
            "wall_delta_ms": round(float(data.get("wall_delta_ms") or 0.0), 2),
            "rss_delta_mib": round(float(data.get("rss_delta_mib") or 0.0), 2),
            "rss_ratio": round(float(data.get("rss_ratio") or 0.0), 2),
            "nix_wall_ms": round(float(nix_p.get("wall_ms") or 0.0), 2),
            "iets_wall_ms": round(float(iets_p.get("wall_ms") or 0.0), 2),
            "nix_peak_rss_mib": round(float(nix_proc.get("peak_rss_bytes") or 0) / (1024.0 * 1024.0), 2),
            "iets_peak_rss_mib": round(float(iets_proc.get("peak_rss_bytes") or 0) / (1024.0 * 1024.0), 2),
            "arena_vs_gc": arena_gc,
            "thunk_call_diff": tc_diff,
        }
        results.append(entry)
        print(
            f"    winner={entry['winner']}, nix={entry['nix_wall_ms']}ms ({entry['nix_peak_rss_mib']} MiB), "
            f"iets={entry['iets_wall_ms']}ms ({entry['iets_peak_rss_mib']} MiB), "
            f"speedup={entry['speedup_factor']}x, equiv={entry['output_equivalent']}",
            flush=True,
        )
    return results


def bench_superopt_nixpkgs_lib() -> dict[str, Any]:
    print(f"\n[5/5] nixperf superopt on {NIXPKGS_ROOT / 'lib'} (-target nix vs -target iets)...", flush=True)
    out: dict[str, Any] = {}
    for target in ("nix", "iets", "both"):
        for min_drop_label, min_drop in (("default_50", "50"), ("sensitive_5", "5")):
            key = f"{target}_{min_drop_label}"
            print(f"  superopt -target {target} -min-drop {min_drop}...", flush=True)
            data, wall_ms = run_cmd_json(
                [
                    str(BENCH_BIN),
                    "superopt",
                    "-target",
                    target,
                    "-min-drop",
                    min_drop,
                    "-format",
                    "json",
                    str(NIXPKGS_ROOT / "lib"),
                ],
                timeout=180,
            )
            opts = data.get("optimizations") or []
            rule_counts: collections.Counter[str] = collections.Counter()
            total_cost_drop = 0.0
            for o in opts:
                total_cost_drop += float(o.get("original_cost", 0.0)) - float(o.get("best_cost", 0.0))
                for r in (o.get("rules_fired") or []):
                    if isinstance(r, dict):
                        rule_counts[str(r.get("name") or r.get("rule") or r)] += 1
                    else:
                        rule_counts[str(r)] += 1
            out[key] = {
                "target": target,
                "min_drop": float(min_drop),
                "wall_ms": round(wall_ms, 1),
                "internal_duration_ms": round(float(data.get("duration_ms") or 0.0), 1),
                "files_scanned": data.get("files_scanned"),
                "sites_explored": data.get("sites_explored"),
                "optimizations_count": len(opts),
                "total_cost_drop": round(total_cost_drop, 2),
                "top_rules": [{"rule": r, "count": c} for r, c in rule_counts.most_common(15)],
                "optimizations": [
                    {
                        "file": os.path.relpath(o.get("file", ""), str(NIXPKGS_ROOT)),
                        "line": o.get("line"),
                        "original": o.get("original"),
                        "optimized": o.get("optimized"),
                        "original_cost": round(float(o.get("original_cost", 0.0)), 1),
                        "best_cost": round(float(o.get("best_cost", 0.0)), 1),
                        "cost_saved_pct": round(float(o.get("cost_saved_pct", 0.0)), 1),
                        "rules_fired": [
                            (r.get("name") or r.get("rule") or str(r)) if isinstance(r, dict) else str(r)
                            for r in (o.get("rules_fired") or [])
                        ],
                    }
                    for o in opts
                ],
            }
            print(
                f"    {key}: wall={wall_ms:.0f}ms, files={data.get('files_scanned')}, "
                f"sites={data.get('sites_explored')}, opts={len(opts)}, total_drop={total_cost_drop:.1f}",
                flush=True,
            )
    return out


def main() -> int:
    ap = argparse.ArgumentParser(description="Real-world nixperf ecosystem & throughput benchmarks")
    ap.add_argument("--lint-runs", type=int, default=3, help="Runs for nixpkgs lint throughput")
    ap.add_argument("--duel-runs", type=int, default=3, help="Runs per evaluator in nixperf duel")
    ap.add_argument(
        "--json-out",
        default=str(Path(__file__).with_name("ecosystem_results.json")),
        help="Output JSON path",
    )
    args = ap.parse_args()

    print(f"Building nixperf to {BENCH_BIN}...", flush=True)
    subprocess.run(
        ["go", "build", "-o", str(BENCH_BIN), "./cmd/nixperf"],
        cwd=str(REPO_ROOT),
        check=True,
    )

    try:
        t0 = time.perf_counter()
        lint_res = bench_lint_nixpkgs(args.lint_runs)
        graph_res = bench_graph_nixfiles()
        hunt_res = bench_complexity_hunt()
        duel_res = bench_duels(args.duel_runs)
        superopt_res = bench_superopt_nixpkgs_lib()

        def git_rev(p: Path) -> str:
            try:
                return subprocess.check_output(
                    ["git", "-C", str(p), "rev-parse", "--short", "HEAD"], text=True
                ).strip()
            except Exception:
                return "unknown"

        report = {
            "metadata": {
                "timestamp_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
                "os": platform.platform(),
                "nix_version": subprocess.check_output(["nix", "--version"], text=True).strip(),
                "iets_version": subprocess.check_output(["iets", "--version"], text=True).strip(),
                "go_version": subprocess.check_output(["go", "version"], text=True).strip(),
                "nixperf_commit": git_rev(REPO_ROOT),
                "nixpkgs_commit": git_rev(NIXPKGS_ROOT),
                "nixfiles_commit": git_rev(NIXFILES_ROOT),
                "total_duration_s": round(time.perf_counter() - t0, 2),
            },
            "lint_nixpkgs": lint_res,
            "graph_nixfiles": graph_res,
            "complexity_hunt": hunt_res,
            "duels": duel_res,
            "superopt_nixpkgs_lib": superopt_res,
        }

        with open(args.json_out, "w", encoding="utf-8") as f:
            json.dump(report, f, indent=2)
        print(f"\nAll ecosystem benchmarks complete! Wrote {args.json_out}.", flush=True)
        return 0
    finally:
        if BENCH_BIN.exists():
            BENCH_BIN.unlink()
            print(f"Cleaned up {BENCH_BIN}.", flush=True)


if __name__ == "__main__":
    raise SystemExit(main())
