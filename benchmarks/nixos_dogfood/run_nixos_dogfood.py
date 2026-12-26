#!/usr/bin/env python3
"""End-to-end NixOS Dogfooding & Optimization Benchmark Harness.

Directly measures:
  1. 26/26 cross-evaluator semantic & exact .drv parity on Nix 2.35.6 and iets 0.4.1.
  2. Multi-run statistical profiling (nixperf profile -runs 5 -warmup 1) +
     nixperf compare (Welch t-test, Mann-Whitney U, 95% bootstrap CI) for:
       - Case 1: Multi-Host NixOS Fleet (per-host nixpkgs + overlays vs shared pkgs)
       - Case 2: NixOS Fleet Registry (types.attrsOf vs types.lazyAttrsOf, PERF070/RT021)
       - Case 3a: Upstream nixpkgs/lib/types.nix:854 (types.attrs PERF002, N=8000)
       - Case 3b: Upstream nixpkgs/lib/types.nix:1242 (types.attrListWith PERF002, N=8000)
  3. Real-world /home/ryantm/p/nixfiles NixOS evaluation workflow (lint, complexity -static,
     refactor, graph, profile nix/iets/-dual/-format pprof, closure, compare -duel).

All numbers saved in benchmarks/nixos_dogfood/results.json are 100% directly measured.
"""

import argparse
import hashlib
import json
import os
import platform
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent


def run_cmd(cmd, cwd=None, check=True):
    proc = subprocess.run(
        cmd,
        cwd=cwd,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if check and proc.returncode != 0:
        raise RuntimeError(
            f"Command failed ({proc.returncode}): {' '.join(cmd)}\n"
            f"STDOUT:\n{proc.stdout[-2000:]}\nSTDERR:\n{proc.stderr[-2000:]}"
        )
    return proc


def resolve_nixpkgs_store_path(nixfiles_dir: str) -> str:
    proc = run_cmd(
        [
            "nix",
            "eval",
            "--impure",
            "--raw",
            "--expr",
            f'(builtins.getFlake "{nixfiles_dir}").inputs.nixpkgs.outPath',
        ]
    )
    return proc.stdout.strip()


def extract_profile_summary(prof: dict) -> dict:
    proc = prof.get("process") or {}
    derived = prof.get("derived") or {}
    stats = prof.get("nix_stats") or {}
    primops = stats.get("primops") or {}
    sets = stats.get("sets") or {}
    lists = stats.get("list") or {}
    nixos = prof.get("nixos_modules") or {}
    peak_rss_bytes = proc.get("peak_rss_bytes") or 0
    return {
        "wall_ms": prof.get("wall_ms"),
        "user_cpu_ms": proc.get("user_cpu_ms"),
        "sys_cpu_ms": proc.get("sys_cpu_ms"),
        "peak_rss_bytes": peak_rss_bytes,
        "peak_rss_mib": round(peak_rss_bytes / (1024.0 * 1024.0), 2),
        "gc_total_bytes": derived.get("gc_total_bytes"),
        "gc_cycles": derived.get("gc_cycles"),
        "thunks": stats.get("nrThunks"),
        "function_calls": stats.get("nrFunctionCalls"),
        "primop_calls": stats.get("nrPrimOpCalls"),
        "derivation_strict": primops.get("derivationStrict"),
        "attr_updates": stats.get("nrOpUpdates"),
        "attr_copied": stats.get("nrOpUpdateValuesCopied"),
        "sets_bytes": sets.get("bytes"),
        "sets_number": sets.get("number"),
        "list_concats": lists.get("concats"),
        "list_elements": lists.get("elements"),
        "list_bytes": lists.get("bytes"),
        "anomalies": [a.get("code") for a in (prof.get("anomalies") or [])],
        "nixos_detected": bool(nixos.get("detected")),
        "nixos_module_share_pct": nixos.get("module_share_pct"),
        "nixos_phases": nixos.get("phase_breakdown"),
        "nixos_top_modules": (nixos.get("top_modules") or [])[:8],
        "nixos_top_options": (nixos.get("top_options") or [])[:8],
    }


def extract_compare_summary(cmp_json: dict) -> dict:
    def pick_stat(obj):
        if not obj:
            return None
        return {
            "delta_pct": obj.get("delta_pct"),
            "p_value": obj.get("p_value"),
            "significant": obj.get("significant"),
            "ci95_low_pct": obj.get("ci_low_pct"),
            "ci95_high_pct": obj.get("ci_high_pct"),
            "method": obj.get("method"),
            "n": obj.get("n"),
        }

    return {
        "wall_delta_ms": cmp_json.get("wall_delta_ms"),
        "wall_delta_pct": cmp_json.get("wall_delta_pct"),
        "rss_delta_kb": cmp_json.get("rss_delta_kb"),
        "rss_delta_pct": cmp_json.get("rss_delta_pct"),
        "gc_bytes_delta": cmp_json.get("gc_bytes_delta"),
        "gc_bytes_delta_pct": cmp_json.get("gc_bytes_delta_pct"),
        "thunks_delta": cmp_json.get("thunks_delta"),
        "thunks_delta_pct": cmp_json.get("thunks_delta_pct"),
        "wall_stat": pick_stat(cmp_json.get("wall_stat")),
        "rss_stat": pick_stat(cmp_json.get("rss_stat")),
        "raw": cmp_json,
    }


def run_parity(nixpkgs_path: str) -> dict:
    parity_file = str(HERE / "parity.nix")
    nix_proc = run_cmd(
        ["nix-instantiate", "--eval", "--strict", "--json", "-I", f"nixpkgs={nixpkgs_path}", parity_file]
    )
    iets_proc = run_cmd(
        ["iets", "eval", "--impure", "--strict", "--json", "--no-cache", "--workers", "1", "-I", f"nixpkgs={nixpkgs_path}", parity_file]
    )
    nix_out = nix_proc.stdout.strip()
    iets_out = iets_proc.stdout.strip()
    if nix_out != iets_out:
        raise RuntimeError(f"Cross-evaluator parity mismatch!\nNix:  {nix_out}\niets: {iets_out}")
    parsed = json.loads(nix_out)
    if not parsed.get("allPassed"):
        raise RuntimeError(f"Parity suite failed: {parsed}")
    return {
        "passed": parsed["passed"],
        "total": parsed["total"],
        "allPassed": parsed["allPassed"],
        "cross_evaluator_identical": True,
        "sha256": hashlib.sha256(nix_out.encode()).hexdigest()[:16],
        "fleetDrvs": parsed["fleetDrvs"],
        "lazyAttrsOfDrv": parsed["lazyAttrsOfDrv"],
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--nixperf", default="/tmp/nixperf-dogfood")
    ap.add_argument("--nixfiles", default="/home/ryantm/p/nixfiles")
    ap.add_argument("--runs", type=int, default=5)
    ap.add_argument("--warmup", type=int, default=1)
    ap.add_argument("--duel-runs", type=int, default=3)
    ap.add_argument("--out", default=str(HERE / "results.json"))
    args = ap.parse_args()

    nix_ver = run_cmd(["nix", "--version"]).stdout.strip()
    iets_ver = run_cmd(["iets", "--version"]).stdout.strip()
    nixpkgs_path = resolve_nixpkgs_store_path(args.nixfiles)

    print(f"[1/4] Verifying 100% cross-evaluator parity (nixpkgs={nixpkgs_path})...", flush=True)
    parity = run_parity(nixpkgs_path)
    print(f"      PASS: {parity['passed']}/{parity['total']} checks, sha256={parity['sha256']}", flush=True)

    cases = [
        {
            "id": "fleet_shared_pkgs",
            "title": "4-Host NixOS Fleet: Per-Host nixpkgs + Overlays vs Shared Top-Level pkgs",
            "before": str(HERE / "fleet_before.nix"),
            "after": str(HERE / "fleet_after.nix"),
            "instantiate_nix": False,
        },
        {
            "id": "lazy_attrsof",
            "title": "NixOS Fleet Command Registry: types.attrsOf vs types.lazyAttrsOf (PERF070/RT021)",
            "before": str(HERE / "lazy_attrsof_before.nix"),
            "after": str(HERE / "lazy_attrsof_after.nix"),
            "instantiate_nix": False,
        },
        {
            "id": "types_attrs_perf002",
            "title": "Upstream nixpkgs/lib/types.nix:854 types.attrs.merge PERF002 (N=8000)",
            "before": str(HERE / "types_attrs_before.nix"),
            "after": str(HERE / "types_attrs_after.nix"),
            "instantiate_nix": True,
        },
        {
            "id": "types_attrlist_perf002",
            "title": "Upstream nixpkgs/lib/types.nix:1242 types.attrListWith PERF002 (N=8000)",
            "before": str(HERE / "types_attrlist_before.nix"),
            "after": str(HERE / "types_attrlist_after.nix"),
            "instantiate_nix": True,
        },
    ]

    results = {
        "environment": {
            "host": platform.platform(),
            "nix_version": nix_ver,
            "iets_version": iets_ver,
            "nixpkgs_store_path": nixpkgs_path,
            "runs": args.runs,
            "warmup": args.warmup,
            "duel_runs": args.duel_runs,
        },
        "parity": parity,
        "optimizations": {},
        "nixfiles_dogfood": {},
    }

    with tempfile.TemporaryDirectory(prefix="nixperf-dogfood-run-") as tmpdir:
        tmp = Path(tmpdir)

        print(f"[2/4] Running {args.runs}-run (+{args.warmup} warmup) benchmarks across nix & iets...", flush=True)
        for c in cases:
            cid = c["id"]
            results["optimizations"][cid] = {"title": c["title"], "evaluators": {}}
            for ev in ("nix", "iets"):
                b_json = tmp / f"{cid}_{ev}_before.json"
                a_json = tmp / f"{cid}_{ev}_after.json"

                for label, fpath, jpath in (("before", c["before"], b_json), ("after", c["after"], a_json)):
                    cmd = [
                        args.nixperf,
                        "profile",
                        "-evaluator",
                        ev,
                        "-impure",
                        "-runs",
                        str(args.runs),
                        "-warmup",
                        str(args.warmup),
                        "-file",
                        fpath,
                        "-json-out",
                        str(jpath),
                        "-out",
                        os.devnull,
                    ]
                    if ev == "nix" and c["instantiate_nix"]:
                        cmd.append("-instantiate")
                    cmd.extend(["--", "-I", f"nixpkgs={nixpkgs_path}"])
                    print(f"      {cid} [{ev}] {label}...", flush=True)
                    run_cmd(cmd)

                cmp_proc = run_cmd([args.nixperf, "compare", "-format", "json", str(b_json), str(a_json)])
                cmp_data = json.loads(cmp_proc.stdout)
                b_data = json.loads(b_json.read_text())
                a_data = json.loads(a_json.read_text())

                b_sum = extract_profile_summary(b_data)
                a_sum = extract_profile_summary(a_data)
                speedup = round(b_sum["wall_ms"] / a_sum["wall_ms"], 3) if a_sum["wall_ms"] else None

                results["optimizations"][cid]["evaluators"][ev] = {
                    "before": b_sum,
                    "after": a_sum,
                    "speedup": speedup,
                    "compare": extract_compare_summary(cmp_data),
                }
                print(
                    f"      => {cid} [{ev}]: {b_sum['wall_ms']:.1f}ms -> {a_sum['wall_ms']:.1f}ms "
                    f"({speedup:.2f}x), RSS {b_sum['peak_rss_mib']:.1f} -> {a_sum['peak_rss_mib']:.1f} MiB",
                    flush=True,
                )

        print("[3/4] Running full nixperf toolkit on real /home/ryantm/p/nixfiles (home1)...", flush=True)
        home1_drv_target = f"{args.nixfiles}#nixosConfigurations.home1.config.system.build.toplevel.drvPath"
        home1_top_target = f"{args.nixfiles}#nixosConfigurations.home1.config.system.build.toplevel"

        lint_proc = run_cmd([args.nixperf, "lint", "-format", "json", args.nixfiles], check=False)
        lint_nixos_proc = run_cmd([args.nixperf, "lint", "-preset", "nixos", "-format", "json", args.nixfiles], check=False)
        cost_proc = run_cmd([args.nixperf, "complexity", "-static", "-format", "json", args.nixfiles], check=False)
        refactor_proc = run_cmd([args.nixperf, "refactor", "-format", "json", args.nixfiles], check=False)
        graph_proc = run_cmd([args.nixperf, "graph", "-format", "json", args.nixfiles], check=False)

        home1_nix_json = tmp / "home1_nix.json"
        home1_iets_json = tmp / "home1_iets.json"
        home1_dual_json = tmp / "home1_dual.json"
        home1_pprof = tmp / "home1.pb.gz"

        run_cmd([args.nixperf, "profile", "-runs", str(args.duel_runs), "-warmup", "1", "-json-out", str(home1_nix_json), "-out", os.devnull, home1_drv_target])
        run_cmd([args.nixperf, "profile", "-evaluator", "iets", "-runs", str(args.duel_runs), "-warmup", "1", "-json-out", str(home1_iets_json), "-out", os.devnull, home1_drv_target])
        run_cmd([args.nixperf, "profile", "-dual", "-json-out", str(home1_dual_json), "-out", os.devnull, home1_drv_target])
        run_cmd([args.nixperf, "profile", "-format", "pprof", "-out", str(home1_pprof), home1_drv_target])
        pprof_size = home1_pprof.stat().st_size

        closure_proc = run_cmd(
            [args.nixperf, "closure", "-evaluator", "nix", "-blast-radius", "systemd,pam,sshd", "-format", "json", home1_top_target]
        )
        duel_proc = run_cmd(
            [args.nixperf, "compare", "-duel", "-runs", str(args.duel_runs), "-warmup", "1", "-format", "json", home1_drv_target]
        )

        # Also capture nixpkgs/lib/modules.nix + types.nix + options.nix static scan
        nixpkgs_lib_dir = "/home/ryantm/p/nixpkgs/lib"
        lib_lint_proc = run_cmd(
            [
                args.nixperf,
                "lint",
                "-preset",
                "nixos",
                "-format",
                "json",
                f"{nixpkgs_lib_dir}/modules.nix",
                f"{nixpkgs_lib_dir}/types.nix",
                f"{nixpkgs_lib_dir}/options.nix",
            ],
            check=False,
        )
        lib_cost_proc = run_cmd(
            [
                args.nixperf,
                "complexity",
                "-static",
                "-format",
                "json",
                f"{nixpkgs_lib_dir}/modules.nix",
                f"{nixpkgs_lib_dir}/types.nix",
                f"{nixpkgs_lib_dir}/options.nix",
            ],
            check=False,
        )

        def maybe_json(text):
            try:
                return json.loads(text)
            except Exception:
                return {"raw": text[:4000]}

        home1_nix = json.loads(home1_nix_json.read_text())
        home1_iets = json.loads(home1_iets_json.read_text())
        home1_dual = json.loads(home1_dual_json.read_text())
        closure_data = maybe_json(closure_proc.stdout)
        duel_data = maybe_json(duel_proc.stdout)

        results["nixfiles_dogfood"] = {
            "target": home1_drv_target,
            "lint_default": maybe_json(lint_proc.stdout),
            "lint_nixos_preset": maybe_json(lint_nixos_proc.stdout),
            "complexity_static": maybe_json(cost_proc.stdout),
            "refactor_dry_run": maybe_json(refactor_proc.stdout),
            "graph": maybe_json(graph_proc.stdout),
            "profile_nix": extract_profile_summary(home1_nix),
            "profile_iets": extract_profile_summary(home1_iets),
            "profile_dual_summary": {
                "eval_ms": (home1_dual.get("eval") or {}).get("wall_ms"),
                "alloc_ms": (home1_dual.get("alloc") or {}).get("wall_ms"),
                "alloc_heavy_bloat": (home1_dual.get("alloc_heavy") or [])[:8],
                "cpu_tight_loops": (home1_dual.get("cpu_tight") or [])[:8],
            },
            "pprof_bytes": pprof_size,
            "closure_summary": {
                "duration_ms": closure_data.get("duration_ms"),
                "summary": closure_data.get("summary"),
                "simulation": closure_data.get("simulation"),
                "top_blast_radius": (closure_data.get("top_blast_radius") or [])[:5],
                "heavy_input_srcs": (closure_data.get("heavy_input_srcs") or [])[:5],
                "duplicate_contents": (closure_data.get("duplicate_contents") or [])[:5],
                "diagnostics": closure_data.get("diagnostics"),
            },
            "duel_home1": duel_data,
            "nixpkgs_module_system_lint": maybe_json(lib_lint_proc.stdout),
            "nixpkgs_module_system_cost": maybe_json(lib_cost_proc.stdout),
        }

    print(f"[4/4] Writing {args.out}...", flush=True)
    Path(args.out).write_text(json.dumps(results, indent=2) + "\n")
    print("DONE.", flush=True)


if __name__ == "__main__":
    main()
