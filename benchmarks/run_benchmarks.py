#!/usr/bin/env python3
"""Reproducible cross-evaluator benchmark suite for nixperf.

Compares Determinate Nix 2.35 vs iets 0.4.1 (--workers 1 and --workers 4)
across 35+ representative Nix patterns & rewrites with:
  - Median-of-N (default 3) wall time, peak RSS (ru_maxrss), and allocator bytes
  - Exact JSON semantic equivalence verification (before == after, nix == iets)
  - Machine-readable JSON + publication-ready Markdown table outputs
"""

from __future__ import annotations

import argparse
import json
import os
import platform
import re
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path
from typing import Any

RE_IETS_HEADER = re.compile(
    r"files=(\d+)\s+thunks=(\d+)\s+calls=(\d+)\s+drvs=(\d+)\s+"
    r"store_adds=(\d+)\s+arena_bytes=(\d+)\s+arena_mapped=(\d+)\s+"
    r"rss_kb=(\d+)(?:\s+compile=([0-9.]+)(ns|µs|us|ms|s))?(?:\s+ir_size=(\d+))?"
)


def parse_iets_stats(stderr_text: str) -> dict[str, Any]:
    m = RE_IETS_HEADER.search(stderr_text)
    if not m:
        return {}
    compile_ms = None
    if m.group(9) and m.group(10):
        val = float(m.group(9))
        unit = m.group(10)
        if unit == "ns":
            compile_ms = val / 1e6
        elif unit in ("µs", "us"):
            compile_ms = val / 1e3
        elif unit == "ms":
            compile_ms = val
        elif unit == "s":
            compile_ms = val * 1e3
    return {
        "files": int(m.group(1)),
        "thunks": int(m.group(2)),
        "calls": int(m.group(3)),
        "arena_bytes": int(m.group(6)),
        "arena_mapped_bytes": int(m.group(7)),
        "rss_kb": int(m.group(8)),
        "compile_ms": compile_ms,
    }


def run_with_rusage(
    cmd: list[str], env: dict[str, str], timeout_s: float
) -> tuple[int, str, str, float, float, int]:
    """Run subprocess and collect exact wall_ms, cpu_ms, and peak RSS (KiB) via wait4."""
    with tempfile.TemporaryFile() as out_f, tempfile.TemporaryFile() as err_f:
        t0 = time.perf_counter()
        proc = subprocess.Popen(cmd, stdout=out_f, stderr=err_f, env=env)
        timed_out = False

        def kill_on_timeout() -> None:
            nonlocal timed_out
            timed_out = True
            try:
                proc.kill()
            except ProcessLookupError:
                pass

        timer = threading.Timer(timeout_s, kill_on_timeout)
        timer.start()
        try:
            _, status, ru = os.wait4(proc.pid, 0)
        finally:
            timer.cancel()
        wall_ms = (time.perf_counter() - t0) * 1000.0

        # Inform Popen that the child has been reaped to avoid warnings on GC.
        if os.WIFEXITED(status):
            rc = os.WEXITSTATUS(status)
        elif os.WIFSIGNALED(status):
            rc = -os.WTERMSIG(status)
        else:
            rc = 1
        proc.returncode = rc

        out_f.seek(0)
        err_f.seek(0)
        stdout = out_f.read().decode("utf-8", errors="replace")
        stderr = err_f.read().decode("utf-8", errors="replace")

        if timed_out:
            raise TimeoutError(f"Command timed out after {timeout_s}s: {' '.join(cmd[:5])}")

        cpu_ms = (ru.ru_utime + ru.ru_stime) * 1000.0
        # On Linux, ru_maxrss is in KiB.
        peak_rss_kb = int(ru.ru_maxrss)
        return rc, stdout, stderr, wall_ms, cpu_ms, peak_rss_kb


def eval_once(evaluator: str, expr: str, timeout_s: float) -> dict[str, Any]:
    env = os.environ.copy()
    if evaluator == "nix":
        with tempfile.NamedTemporaryFile(prefix="nixstats-", suffix=".json", delete=False) as tf:
            stats_path = tf.name
        try:
            env["NIX_SHOW_STATS"] = "1"
            env["NIX_SHOW_STATS_PATH"] = stats_path
            cmd = [
                "nix",
                "eval",
                "--no-eval-cache",
                "--impure",
                "--json",
                "--expr",
                expr,
            ]
            rc, stdout, stderr, wall_ms, cpu_ms, peak_rss_kb = run_with_rusage(
                cmd, env, timeout_s
            )
            stats: dict[str, Any] = {}
            if os.path.exists(stats_path) and os.path.getsize(stats_path) > 0:
                with open(stats_path, "r", encoding="utf-8") as sf:
                    stats = json.load(sf)
        finally:
            if os.path.exists(stats_path):
                os.unlink(stats_path)

        gc = stats.get("gc", {})
        lst = stats.get("list", {})
        return {
            "rc": rc,
            "stdout": stdout.strip(),
            "stderr": stderr.strip(),
            "wall_ms": wall_ms,
            "cpu_ms": float(stats.get("cpuTime", cpu_ms / 1000.0)) * 1000.0,
            "peak_rss_mb": peak_rss_kb / 1024.0,
            "alloc_mb": float(gc.get("totalBytes", 0)) / (1024.0 * 1024.0),
            "gc_cycles": int(gc.get("cycles", 0)),
            "thunks": int(stats.get("nrThunks", 0)),
            "calls": int(stats.get("nrFunctionCalls", 0)),
            "primops": int(stats.get("nrPrimOpCalls", 0)),
            "list_concats": int(lst.get("concats", 0)),
            "op_updates": int(stats.get("nrOpUpdates", 0)),
        }

    elif evaluator in ("iets_w1", "iets_w4"):
        workers = "1" if evaluator == "iets_w1" else "4"
        env["IETS_STATS"] = "1"
        env["IETS_PROGRESS"] = "0"
        cmd = [
            "iets",
            "eval",
            "--no-cache",
            "--impure",
            "--strict",
            "--json",
            "--workers",
            workers,
            "--expr",
            expr,
        ]
        rc, stdout, stderr, wall_ms, cpu_ms, peak_rss_kb = run_with_rusage(
            cmd, env, timeout_s
        )
        istats = parse_iets_stats(stderr)
        rss_kb = max(peak_rss_kb, istats.get("rss_kb", 0))
        return {
            "rc": rc,
            "stdout": stdout.strip(),
            "stderr": stderr.strip(),
            "wall_ms": wall_ms,
            "cpu_ms": cpu_ms,
            "peak_rss_mb": rss_kb / 1024.0,
            "alloc_mb": float(istats.get("arena_bytes", 0)) / (1024.0 * 1024.0),
            "arena_mapped_mb": float(istats.get("arena_mapped_bytes", 0)) / (1024.0 * 1024.0),
            "thunks": int(istats.get("thunks", 0)),
            "calls": int(istats.get("calls", 0)),
            "compile_ms": istats.get("compile_ms"),
        }
    else:
        raise ValueError(f"Unknown evaluator: {evaluator}")


def measure_variant(
    evaluator: str, expr: str, runs: int, timeout_s: float
) -> dict[str, Any]:
    samples: list[dict[str, Any]] = []
    parsed_val: Any = None
    for i in range(runs):
        s = eval_once(evaluator, expr, timeout_s)
        if s["rc"] != 0:
            raise RuntimeError(
                f"{evaluator} failed (rc={s['rc']}) on run {i+1}: {s['stderr'][:400]}"
            )
        val = json.loads(s["stdout"])
        if i == 0:
            parsed_val = val
        elif val != parsed_val:
            raise RuntimeError(f"Non-deterministic output on {evaluator} between runs")
        samples.append(s)

    walls = [s["wall_ms"] for s in samples]
    cpus = [s["cpu_ms"] for s in samples]
    rss = [s["peak_rss_mb"] for s in samples]
    allocs = [s["alloc_mb"] for s in samples]
    thunks = [s["thunks"] for s in samples]
    calls = [s["calls"] for s in samples]

    out: dict[str, Any] = {
        "wall_ms_median": round(statistics.median(walls), 2),
        "wall_ms_min": round(min(walls), 2),
        "wall_ms_max": round(max(walls), 2),
        "wall_ms_runs": [round(w, 2) for w in walls],
        "cpu_ms_median": round(statistics.median(cpus), 2),
        "peak_rss_mb_median": round(statistics.median(rss), 2),
        "alloc_mb_median": round(statistics.median(allocs), 3),
        "thunks_median": int(statistics.median(thunks)),
        "calls_median": int(statistics.median(calls)),
        "value_hash_repr": json.dumps(parsed_val, sort_keys=True)[:120],
        "_parsed_value": parsed_val,
    }
    if evaluator == "nix":
        out["gc_cycles_median"] = int(statistics.median([s["gc_cycles"] for s in samples]))
    else:
        out["arena_mapped_mb_median"] = round(
            statistics.median([s.get("arena_mapped_mb", 0.0) for s in samples]), 2
        )
    return out


def get_env_metadata() -> dict[str, str]:
    def cmd_out(args: list[str]) -> str:
        try:
            return subprocess.check_output(args, stderr=subprocess.STDOUT, text=True).strip()
        except Exception:
            return "unknown"

    cpu_model = "unknown"
    try:
        with open("/proc/cpuinfo", "r", encoding="utf-8") as f:
            for line in f:
                if line.startswith("model name"):
                    cpu_model = line.split(":", 1)[1].strip()
                    break
    except Exception:
        pass

    return {
        "timestamp_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "hostname": platform.node(),
        "os": platform.platform(),
        "cpu_model": cpu_model,
        "cpu_count": str(os.cpu_count() or 0),
        "nix_version": cmd_out(["nix", "--version"]),
        "iets_version": cmd_out(["iets", "--version"]),
        "python_version": platform.python_version(),
    }


def safe_ratio(a: float, b: float) -> float | None:
    if b <= 0:
        return None
    return round(a / b, 2)


def render_markdown(report: dict[str, Any]) -> str:
    lines: list[str] = []
    meta = report["metadata"]
    lines.append("# Cross-Evaluator Benchmark Suite Results")
    lines.append("")
    lines.append(
        f"- **Nix**: `{meta['nix_version']}` | **iets**: `{meta['iets_version']}` | "
        f"**Runs**: median of {report['runs']} | **CPU**: {meta['cpu_model']} ({meta['cpu_count']} logical CPUs)"
    )
    lines.append(
        f"- **Cases**: {report['summary']['total_cases']} total, "
        f"{report['summary']['equiv_passed']}/{report['summary']['total_cases']} semantic equivalence passed"
    )
    lines.append("")
    lines.append(
        "| Case | Category | Nix Before (ms) | Nix After (ms) | Nix Speedup | "
        "iets-1w Before (ms) | iets-1w After (ms) | iets-1w Speedup | "
        "iets-4w After (ms) | Nix/iets-1w (Before) | Nix/iets-1w (After) | "
        "Nix RSS B->A (MiB) | iets-1w Arena B->A (MiB) | Equiv |"
    )
    lines.append(
        "|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|:---:|"
    )
    for r in report["results"]:
        nb = r["before"]["nix"]
        na = r["after"]["nix"]
        ib1 = r["before"]["iets_w1"]
        ia1 = r["after"]["iets_w1"]
        ia4 = r["after"]["iets_w4"]
        ns = r["ratios"]["nix_rewrite_speedup"]
        is1 = r["ratios"]["iets_w1_rewrite_speedup"]
        ni_b = r["ratios"]["nix_over_iets_w1_before"]
        ni_a = r["ratios"]["nix_over_iets_w1_after"]
        eq = "PASS" if r["equiv_ok"] else "FAIL"
        lines.append(
            f"| `{r['id']}` | `{r['category']}` | "
            f"{nb['wall_ms_median']:.1f} | {na['wall_ms_median']:.1f} | **{ns:.2f}x** | "
            f"{ib1['wall_ms_median']:.1f} | {ia1['wall_ms_median']:.1f} | **{is1:.2f}x** | "
            f"{ia4['wall_ms_median']:.1f} | {ni_b:.2f}x | {ni_a:.2f}x | "
            f"{nb['peak_rss_mb_median']:.1f} -> {na['peak_rss_mb_median']:.1f} | "
            f"{ib1['alloc_mb_median']:.2f} -> {ia1['alloc_mb_median']:.2f} | {eq} |"
        )
    lines.append("")
    return "\n".join(lines)


def main() -> int:
    ap = argparse.ArgumentParser(description="Cross-evaluator Nix vs iets benchmark suite")
    ap.add_argument(
        "--cases",
        default=str(Path(__file__).with_name("cases.json")),
        help="Path to cases.json",
    )
    ap.add_argument("--runs", type=int, default=3, help="Measured runs per variant (median)")
    ap.add_argument("--timeout", type=float, default=45.0, help="Per-invocation timeout (seconds)")
    ap.add_argument("--filter", default="", help="Only run cases whose id or category contains this")
    ap.add_argument(
        "--json-out",
        default=str(Path(__file__).with_name("results_cross_eval.json")),
        help="Output JSON path",
    )
    ap.add_argument(
        "--md-out",
        default=str(Path(__file__).with_name("cross_eval_table.md")),
        help="Output Markdown summary table path",
    )
    args = ap.parse_args()

    with open(args.cases, "r", encoding="utf-8") as f:
        cases = json.load(f)

    if args.filter:
        cases = [
            c
            for c in cases
            if args.filter in c["id"] or args.filter in c["category"]
        ]

    evaluators = ["nix", "iets_w1", "iets_w4"]
    results: list[dict[str, Any]] = []
    equiv_passed = 0
    t_suite_start = time.perf_counter()

    for idx, case in enumerate(cases, 1):
        cid = case["id"]
        print(f"[{idx:02d}/{len(cases):02d}] {cid} ({case['category']}) ...", flush=True)
        before_res: dict[str, Any] = {}
        after_res: dict[str, Any] = {}
        vals: dict[str, Any] = {}

        for ev in evaluators:
            b = measure_variant(ev, case["before"], args.runs, args.timeout)
            vals[f"before_{ev}"] = b.pop("_parsed_value")
            before_res[ev] = b

            a = measure_variant(ev, case["after"], args.runs, args.timeout)
            vals[f"after_{ev}"] = a.pop("_parsed_value")
            after_res[ev] = a

        ref = vals["before_nix"]
        equiv_ok = all(v == ref for v in vals.values())
        if equiv_ok:
            equiv_passed += 1
        else:
            print(f"  [!] SEMANTIC MISMATCH in {cid}!", file=sys.stderr, flush=True)
            for k, v in vals.items():
                if v != ref:
                    print(f"      {k}: {str(v)[:100]} != {str(ref)[:100]}", file=sys.stderr)

        nb_w = before_res["nix"]["wall_ms_median"]
        na_w = after_res["nix"]["wall_ms_median"]
        ib1_w = before_res["iets_w1"]["wall_ms_median"]
        ia1_w = after_res["iets_w1"]["wall_ms_median"]
        ib4_w = before_res["iets_w4"]["wall_ms_median"]
        ia4_w = after_res["iets_w4"]["wall_ms_median"]

        ratios = {
            "nix_rewrite_speedup": safe_ratio(nb_w, na_w) or 0.0,
            "iets_w1_rewrite_speedup": safe_ratio(ib1_w, ia1_w) or 0.0,
            "iets_w4_rewrite_speedup": safe_ratio(ib4_w, ia4_w) or 0.0,
            "nix_over_iets_w1_before": safe_ratio(nb_w, ib1_w) or 0.0,
            "nix_over_iets_w1_after": safe_ratio(na_w, ia1_w) or 0.0,
            "nix_over_iets_w4_after": safe_ratio(na_w, ia4_w) or 0.0,
            "iets_w1_over_w4_after": safe_ratio(ia1_w, ia4_w) or 0.0,
            "iets_w1_arena_reduction": safe_ratio(
                before_res["iets_w1"]["alloc_mb_median"],
                after_res["iets_w1"]["alloc_mb_median"],
            ),
            "nix_alloc_reduction": safe_ratio(
                before_res["nix"]["alloc_mb_median"],
                after_res["nix"]["alloc_mb_median"],
            ),
        }

        print(
            f"       nix: {nb_w:6.1f}->{na_w:6.1f}ms ({ratios['nix_rewrite_speedup']:5.2f}x) | "
            f"iets-1w: {ib1_w:6.1f}->{ia1_w:6.1f}ms ({ratios['iets_w1_rewrite_speedup']:5.2f}x) | "
            f"iets-4w: {ib4_w:6.1f}->{ia4_w:6.1f}ms | equiv={'OK' if equiv_ok else 'FAIL'}",
            flush=True,
        )

        results.append(
            {
                "id": cid,
                "category": case["category"],
                "title": case["title"],
                "description": case["description"],
                "equiv_ok": equiv_ok,
                "before": before_res,
                "after": after_res,
                "ratios": ratios,
            }
        )

    elapsed_s = round(time.perf_counter() - t_suite_start, 2)

    nix_over_iets_before = [r["ratios"]["nix_over_iets_w1_before"] for r in results]
    nix_over_iets_after = [r["ratios"]["nix_over_iets_w1_after"] for r in results]
    nix_speedups = [r["ratios"]["nix_rewrite_speedup"] for r in results]
    iets_speedups = [r["ratios"]["iets_w1_rewrite_speedup"] for r in results]

    report = {
        "metadata": get_env_metadata(),
        "runs": args.runs,
        "suite_duration_s": elapsed_s,
        "summary": {
            "total_cases": len(results),
            "equiv_passed": equiv_passed,
            "median_nix_over_iets_w1_before": round(statistics.median(nix_over_iets_before), 2)
            if nix_over_iets_before
            else 0.0,
            "median_nix_over_iets_w1_after": round(statistics.median(nix_over_iets_after), 2)
            if nix_over_iets_after
            else 0.0,
            "median_nix_rewrite_speedup": round(statistics.median(nix_speedups), 2)
            if nix_speedups
            else 0.0,
            "median_iets_w1_rewrite_speedup": round(statistics.median(iets_speedups), 2)
            if iets_speedups
            else 0.0,
            "iets_faster_count_before": sum(1 for x in nix_over_iets_before if x > 1.0),
            "iets_faster_count_after": sum(1 for x in nix_over_iets_after if x > 1.0),
        },
        "results": results,
    }

    with open(args.json_out, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2)

    md = render_markdown(report)
    with open(args.md_out, "w", encoding="utf-8") as f:
        f.write(md)

    print(
        f"\nCompleted {len(results)} cases in {elapsed_s}s "
        f"(equiv {equiv_passed}/{len(results)}). "
        f"Wrote {args.json_out} and {args.md_out}.",
        flush=True,
    )
    return 0 if equiv_passed == len(results) else 1


if __name__ == "__main__":
    raise SystemExit(main())
