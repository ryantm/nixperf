#!/usr/bin/env python3
"""Reproducible parity verifier and statistical cross-evaluator benchmark runner
for the 4 real-world nixpkgs/lib/lists.nix case studies:
  1. lib.lists.unique         (nixpkgs/lib/lists.nix:1981)
  2. lib.lists.allUnique      (nixpkgs/lib/lists.nix:2048)
  3. lib.lists.subtractLists  (nixpkgs/lib/lists.nix:2116)
  4. lib.lists.intersectLists (nixpkgs/lib/lists.nix:2082)

Uses nixperf's own `profile -runs 5 -warmup 1` + `compare -format json` engine
(Welch's t-test, Mann-Whitney U, 95% bootstrap CI) on BOTH Determinate Nix 2.35
and Rust iets 0.4.1.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import platform
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent

CASE_STUDIES = [
    ("unique", "unique.nix", "lib.lists.unique", "lib/lists.nix:1981"),
    ("allUnique", "all_unique.nix", "lib.lists.allUnique", "lib/lists.nix:2048"),
    ("subtractLists", "subtract_lists.nix", "lib.lists.subtractLists", "lib/lists.nix:2116"),
    ("intersectLists", "intersect_lists.nix", "lib.lists.intersectLists", "lib/lists.nix:2082"),
]

DEFAULT_SIZES = [10, 50, 200, 500, 1000, 2000, 4000]


def run_cmd(cmd: list[str], cwd: Path | None = None) -> subprocess.CompletedProcess[str]:
    res = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(
            f"Command failed ({res.returncode}): {' '.join(cmd)}\n"
            f"STDOUT:\n{res.stdout}\nSTDERR:\n{res.stderr}"
        )
    return res


def verify_parity(nixpkgs_path: str | None) -> dict:
    parity_file = str(HERE / "parity.nix")
    nix_cmd = ["nix-instantiate", "--eval", "--strict", "--json", parity_file]
    iets_cmd = ["iets", "eval", "--strict", "--json", "--no-cache", parity_file]
    if nixpkgs_path and Path(nixpkgs_path).exists():
        nix_cmd += ["--arg", "nixpkgsPath", nixpkgs_path]
        iets_cmd += ["--impure", "--arg", "nixpkgsPath", nixpkgs_path]
    else:
        nix_cmd += ["--arg", "nixpkgsPath", "null"]
        iets_cmd += ["--arg", "nixpkgsPath", "null"]

    nix_res = json.loads(run_cmd(nix_cmd).stdout)
    iets_res = json.loads(run_cmd(iets_cmd).stdout)

    if not nix_res["all_passed"]:
        raise AssertionError(f"Nix parity failed: {nix_res['failed_names']}")
    if not iets_res["all_passed"]:
        raise AssertionError(f"iets parity failed: {iets_res['failed_names']}")
    if nix_res != iets_res:
        raise AssertionError("Cross-evaluator parity mismatch between Nix 2.35 and iets 0.4.1!")

    # Also verify exact output equality for every benchmark harness at N=200 (strings & ints)
    harness_checks = []
    for key, filename, _, _ in CASE_STUDIES:
        f = str(HERE / filename)
        for mode in ("strings", "ints"):
            vals = {}
            for ev, base_cmd in (
                ("nix", ["nix-instantiate", "--eval", "--strict", "--json", f]),
                ("iets", ["iets", "eval", "--strict", "--json", "--no-cache", f]),
            ):
                for variant in ("baseline", "optimized"):
                    out = json.loads(
                        run_cmd(
                            base_cmd
                            + ["--argstr", "variant", variant, "--arg", "n", "200", "--argstr", "mode", mode]
                        ).stdout
                    )
                    vals[(ev, variant)] = out
            unique_vals = set(vals.values())
            if len(unique_vals) != 1:
                raise AssertionError(f"Harness mismatch for {key} ({mode}): {vals}")
            harness_checks.append({"case": key, "mode": mode, "n": 200, "value": next(iter(unique_vals)), "pass": True})

    return {
        "total_cases": nix_res["total"],
        "passed": nix_res["passed"],
        "checked_upstream_nixpkgs": nix_res["checked_upstream"],
        "cross_evaluator_identical": nix_res == iets_res,
        "harness_checks": harness_checks,
    }


def extract_profile_metrics(prof: dict, evaluator: str) -> dict:
    mr = prof.get("multi_run") or {}
    ns = prof.get("nix_stats") or {}
    ist = prof.get("iets_stats") or {}
    proc = prof.get("process") or {}

    peak_rss = mr.get("median_peak_rss_bytes") or proc.get("peak_rss_bytes") or 0
    if evaluator == "iets" and not peak_rss:
        peak_rss = ist.get("rss_bytes", 0)

    out = {
        "wall_ms": mr.get("median_wall_ms", prof.get("wall_ms", 0.0)),
        "wall_min_ms": mr.get("min_wall_ms", prof.get("wall_ms", 0.0)),
        "wall_max_ms": mr.get("max_wall_ms", prof.get("wall_ms", 0.0)),
        "peak_rss_bytes": peak_rss,
        "peak_rss_mib": round(peak_rss / (1024 * 1024), 2),
        "stdout_hash": prof.get("stdout_hash", ""),
    }

    if evaluator == "nix":
        out.update(
            {
                "nr_op_updates": ns.get("nrOpUpdates", 0),
                "nr_function_calls": ns.get("nrFunctionCalls", 0),
                "values": (ns.get("values") or {}).get("number", 0),
                "list_elements": (ns.get("list") or {}).get("elements", 0),
                "gc_total_bytes": (ns.get("gc") or {}).get("totalBytes", 0),
                "cpu_time_ms": round(ns.get("cpuTime", 0.0) * 1000.0, 3),
            }
        )
    else:
        buckets = ist.get("buckets") or {}
        out.update(
            {
                "calls": ist.get("calls", 0),
                "thunks": ist.get("thunks", 0),
                "arena_bytes": ist.get("arena_bytes", 0),
                "arena_mib": round(ist.get("arena_bytes", 0) / (1024 * 1024), 3),
                "list_concat_bytes": (buckets.get("list_concat") or {}).get("bytes", 0),
                "iets_rss_bytes": ist.get("rss_bytes", 0),
            }
        )
    return out


def extract_compare_stats(cmp_json: dict) -> dict:
    wall_metric = next((m for m in cmp_json.get("metrics", []) if m.get("name") == "Wall Time"), None)
    rss_metric = next((m for m in cmp_json.get("metrics", []) if m.get("name") == "Peak RSS"), None)
    st = (wall_metric or {}).get("stats") or {}
    return {
        "verdict": cmp_json.get("verdict", ""),
        "wall_delta_pct": round((wall_metric or {}).get("delta_pct", 0.0), 2),
        "rss_delta_pct": round((rss_metric or {}).get("delta_pct", 0.0), 2),
        "ci_low_pct": round(st.get("ci_low_pct", 0.0), 2) if st else None,
        "ci_high_pct": round(st.get("ci_high_pct", 0.0), 2) if st else None,
        "welch_p": st.get("welch_p") if st else None,
        "mann_whitney_p": st.get("mann_whitney_p") if st else None,
        "p_value": st.get("p_value") if st else None,
        "test": st.get("test") if st else None,
        "significant": st.get("significant") if st else None,
    }


def benchmark_pair(
    nixperf_bin: str,
    harness_file: Path,
    evaluator: str,
    n: int,
    mode: str,
    runs: int,
    warmup: int,
    batch: int = 500,
) -> dict:
    with tempfile.TemporaryDirectory(prefix="nixperf_cs_") as td:
        base_json = os.path.join(td, "base.json")
        opt_json = os.path.join(td, "opt.json")

        for variant, out_path in (("baseline", base_json), ("optimized", opt_json)):
            expr = (
                f'(import "{harness_file}") '
                f'{{ variant = "{variant}"; n = {n}; mode = "{mode}"; batch = {batch}; }}'
            )
            cmd = [
                nixperf_bin,
                "profile",
                "-evaluator",
                evaluator,
                "-impure",
                "-runs",
                str(runs),
                "-warmup",
                str(warmup),
                "-no-auto-resample",
                "-format",
                "json",
                "-expr",
                expr,
                "-out",
                out_path,
            ]
            if evaluator == "nix":
                cmd.insert(cmd.index("-runs"), "-instantiate")
            run_cmd(cmd)

        cmp_raw = run_cmd([nixperf_bin, "compare", "-format", "json", base_json, opt_json]).stdout
        base_prof = json.loads(Path(base_json).read_text())
        opt_prof = json.loads(Path(opt_json).read_text())
        cmp_prof = json.loads(cmp_raw)

        bm = extract_profile_metrics(base_prof, evaluator)
        om = extract_profile_metrics(opt_prof, evaluator)
        if bm["stdout_hash"] and om["stdout_hash"] and bm["stdout_hash"] != om["stdout_hash"]:
            raise AssertionError(
                f"Runtime stdout_hash mismatch for {harness_file.name} ({evaluator}, N={n}, mode={mode})"
            )

        speedup = round(bm["wall_ms"] / om["wall_ms"], 2) if om["wall_ms"] > 0 else 0.0
        return {
            "evaluator": evaluator,
            "n": n,
            "mode": mode,
            "runs": runs,
            "warmup": warmup,
            "baseline": bm,
            "optimized": om,
            "speedup": speedup,
            "compare": extract_compare_stats(cmp_prof),
        }


def main() -> int:
    ap = argparse.ArgumentParser(description="Run nixpkgs/lib case-study parity & statistical benchmarks.")
    ap.add_argument("--nixperf", default="/tmp/nixperf-lab", help="Path to nixperf binary")
    ap.add_argument("--nixpkgs", default="/home/ryantm/p/nixpkgs", help="Optional path to nixpkgs checkout")
    ap.add_argument("--runs", type=int, default=5, help="Measured runs per variant (default: 5)")
    ap.add_argument("--warmup", type=int, default=1, help="Warmup runs per variant (default: 1)")
    ap.add_argument(
        "--sizes",
        default=",".join(str(x) for x in DEFAULT_SIZES),
        help="Comma-separated sizes N to sweep (default: 10,50,200,500,1000,2000,4000)",
    )
    ap.add_argument("--parity-only", action="store_true", help="Run only semantic parity verification")
    ap.add_argument("--out", default=str(HERE / "results.json"), help="Output JSON path")
    args = ap.parse_args()

    print("[1/3] Running exhaustive semantic parity verification on Nix 2.35 and iets 0.4.1...", flush=True)
    parity = verify_parity(args.nixpkgs)
    print(
        f"  PASS: {parity['passed']}/{parity['total_cases']} parity assertions identical across "
        f"baseline, optimized, upstream={parity['checked_upstream_nixpkgs']}, and nix==iets!",
        flush=True,
    )
    if args.parity_only:
        return 0

    nixperf_bin = args.nixperf
    if not shutil.which(nixperf_bin) and not Path(nixperf_bin).exists():
        raise FileNotFoundError(f"nixperf binary not found at {nixperf_bin}")

    sizes = [int(x.strip()) for x in args.sizes.split(",") if x.strip()]

    nix_ver = run_cmd(["nix-instantiate", "--version"]).stdout.strip()
    iets_ver = run_cmd(["iets", "--version"]).stdout.strip()
    nixpkgs_rev = ""
    if args.nixpkgs and Path(args.nixpkgs).exists():
        nixpkgs_rev = run_cmd(["git", "rev-parse", "--short", "HEAD"], cwd=Path(args.nixpkgs)).stdout.strip()

    report: dict = {
        "timestamp_utc": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "environment": {
            "platform": platform.platform(),
            "nix_version": nix_ver,
            "iets_version": iets_ver,
            "nixpkgs_rev": nixpkgs_rev,
            "runs": args.runs,
            "warmup": args.warmup,
            "sizes": sizes,
        },
        "parity": parity,
        "case_studies": {},
    }

    print(f"[2/3] Running statistical benchmarks (runs={args.runs}, warmup={args.warmup}, sizes={sizes})...", flush=True)
    for key, filename, qual_name, loc in CASE_STUDIES:
        harness = HERE / filename
        cs_entry = {
            "function": qual_name,
            "location": loc,
            "harness": filename,
            "scaling": {"nix": [], "iets": []},
            "small_batch": {},
            "ints_1000": {},
        }
        print(f"\n=== {qual_name} ({loc}) ===", flush=True)
        for ev in ("nix", "iets"):
            for n in sizes:
                res = benchmark_pair(nixperf_bin, harness, ev, n=n, mode="strings", runs=args.runs, warmup=args.warmup)
                cs_entry["scaling"][ev].append(res)
                c = res["compare"]
                sig = "*" if c["significant"] else " "
                print(
                    f"  [{ev:4s}] N={n:4d} strings: {res['baseline']['wall_ms']:7.2f} -> {res['optimized']['wall_ms']:6.2f} ms "
                    f"({res['speedup']:5.2f}x, p={c['p_value']:.4f}{sig}, verdict={c['verdict']})",
                    flush=True,
                )

            # Small-N unmasked regression check: 5000 calls at N=8
            sb = benchmark_pair(
                nixperf_bin, harness, ev, n=8, mode="small_batch", runs=args.runs, warmup=args.warmup, batch=5000
            )
            cs_entry["small_batch"][ev] = sb
            print(
                f"  [{ev:4s}] 5000xN=8 batch: {sb['baseline']['wall_ms']:7.2f} -> {sb['optimized']['wall_ms']:6.2f} ms "
                f"({sb['speedup']:5.2f}x, delta={sb['compare']['wall_delta_pct']:+.2f}%, p={sb['compare']['p_value']:.4f})",
                flush=True,
            )

            # Integer fast-path verification at N=2000
            int_res = benchmark_pair(
                nixperf_bin, harness, ev, n=2000, mode="ints", runs=args.runs, warmup=args.warmup
            )
            cs_entry["ints_1000"][ev] = int_res
            print(
                f"  [{ev:4s}] N=2000 ints:    {int_res['baseline']['wall_ms']:7.2f} -> {int_res['optimized']['wall_ms']:6.2f} ms "
                f"({int_res['speedup']:5.2f}x, p={int_res['compare']['p_value']:.4f})",
                flush=True,
            )

        report["case_studies"][key] = cs_entry

    out_path = Path(args.out)
    out_path.write_text(json.dumps(report, indent=2) + "\n")
    print(f"\n[3/3] Wrote full results to {out_path}", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
