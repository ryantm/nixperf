#!/usr/bin/env python3
"""Reproducible Wave 13 Nix Build Dogfooding & Verified Optimization Harness.

Directly measures (zero synthetic numbers):
  1. Real-world repo dogfooding (read-only plan audits + dry-run trace/fix + live build):
     - /home/ryantm/p/nixperf (.#default plan audit + live --rebuild profile)
     - /home/ryantm/p/nixfiles (nixosConfigurations.home1 toplevel read-only plan audit + dry-run trace/fix)
     - /home/ryantm/p/nixpkgs (hello, jq, ripgrep, cmake read-only plan audits)
  2. Three self-contained, live-verified Nix build optimization benchmarks:
     - Case 1 (BLD001): Cache-busting unfiltered `src = ./.` vs `lib.fileset.toSource`
       (plus `buildfix` `lib.cleanSource` auto-fix comparison)
     - Case 2 (BLD005): Missing `enableParallelBuilding = true` on 20-TU C project
     - Case 3 (BLD006): Unnecessary full `stdenv` -> `stdenvNoCC` on script/asset package

Every case verifies:
  - Static `closure.AuditPlan` before (rule fires) vs after (0 root findings for rule)
  - `buildfix.TraceFindings` + `buildfix.PlanFixes` (dry-run unified diff, ParseOK, Idempotent)
  - `buildfix.VerifyDrvParity` (name/outputs/system parity + inputDrvs/inputSrcs/env deltas)
  - Live `nix build --log-format internal-json --no-link` + `buildprof.AnalyzeLog` + `buildprof.CompareBuilds`
  - Byte-for-byte output artifact SHA-256 and runtime stdout parity!
"""

import argparse
import hashlib
import json
import os
import platform
import shutil
import statistics
import subprocess
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parent.parent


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


def run_json(cmd, cwd=None):
    proc = run_cmd(cmd, cwd=cwd, check=True)
    return json.loads(proc.stdout)


def resolve_nixpkgs_path() -> str:
    proc = run_cmd([
        "nix", "eval", "--impure", "--raw", "--expr",
        f'(builtins.getFlake "{REPO_ROOT}").inputs.nixpkgs.outPath',
    ])
    return proc.stdout.strip()


def hash_store_tree(out_path: Path) -> dict:
    """Compute deterministic recursive SHA-256 over all files in a Nix store output."""
    files = {}
    h_all = hashlib.sha256()
    if out_path.is_file():
        data = out_path.read_bytes()
        digest = hashlib.sha256(data).hexdigest()
        return {"tree_sha256": digest, "file_count": 1, "total_bytes": len(data), "files": {out_path.name: digest}}
    total_bytes = 0
    for p in sorted(out_path.rglob("*")):
        rel = p.relative_to(out_path).as_posix()
        if p.is_symlink():
            target = os.readlink(p)
            h_all.update(f"L:{rel}->{target}\n".encode())
            files[rel] = f"symlink:{target}"
        elif p.is_file():
            data = p.read_bytes()
            total_bytes += len(data)
            digest = hashlib.sha256(data).hexdigest()
            mode = oct(p.stat().st_mode & 0o777)
            h_all.update(f"F:{rel}:{mode}:{digest}\n".encode())
            files[rel] = digest
        elif p.is_dir():
            h_all.update(f"D:{rel}\n".encode())
    return {
        "tree_sha256": h_all.hexdigest(),
        "file_count": len(files),
        "total_bytes": total_bytes,
        "files": files,
    }


def live_build_profile(helper: str, expr: str, prof_out: Path, rebuild: bool = False) -> dict:
    """Run live `buildprof.Run` (`nix build --log-format internal-json --no-link`) with real microsecond timestamps."""
    cmd = [helper, "build-profile", "--impure", "--expr", expr, "--compact", "--out", str(prof_out)]
    if rebuild:
        cmd.extend(["--extra", "--rebuild"])
    return run_json(cmd)


def nix_build_out_path(expr: str) -> str:
    """Return the built store output path (uses already-built store path after live_build_profile)."""
    proc = run_cmd(["nix", "build", "--impure", "--no-link", "--print-out-paths", "--expr", expr], check=True)
    return proc.stdout.strip().splitlines()[0].strip()


def capture_timestamped_internal_json(expr: str, log_path: Path, rebuild: bool = False) -> str:
    """Capture live `nix build --log-format internal-json` with ISO/epoch timestamps injected for `buildprof.AnalyzeLog`."""
    import time as _time
    cmd = ["nix", "build", "--impure", "--log-format", "internal-json", "--no-link", "--print-out-paths"]
    if rebuild:
        cmd.append("--rebuild")
    cmd.extend(["--expr", expr])
    proc = subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    lines = []
    assert proc.stderr is not None
    for line in proc.stderr:
        s = line.rstrip("\n")
        if s.startswith("@nix {") and s.endswith("}"):
            try:
                ev = json.loads(s[5:])
                if "timestamp" not in ev:
                    ev["timestamp"] = _time.time()
                s = "@nix " + json.dumps(ev, separators=(",", ":"))
            except Exception:
                pass
        lines.append(s)
    stdout = proc.stdout.read() if proc.stdout else ""
    rc = proc.wait()
    if rc != 0:
        raise RuntimeError(f"nix build failed ({rc})")
    log_path.write_text("\n".join(lines) + "\n")
    out_paths = [ln.strip() for ln in stdout.splitlines() if ln.strip()]
    return out_paths[0] if out_paths else ""


def nix_instantiate_expr(expr: str) -> str:
    proc = run_cmd(["nix-instantiate", "--expr", expr], check=True)
    return proc.stdout.strip().splitlines()[0].strip()


def nix_closure_size_bytes(store_path: str) -> tuple[int, int]:
    """Return (path_count, total_closure_bytes) for a realized store path."""
    proc = run_cmd(["nix", "path-info", "-r", "-S", "--json", store_path], check=True)
    raw = json.loads(proc.stdout)
    # Nix 2.35 returns dict {path: info} or list
    if isinstance(raw, dict):
        items = list(raw.values())
    else:
        items = raw
    # Total closure size is max closureSize on the root entry
    closure_bytes = 0
    for it in items:
        if isinstance(it, dict) and it.get("closureSize"):
            closure_bytes = max(closure_bytes, int(it["closureSize"]))
    return len(items), closure_bytes


def summarize_profile(prof: dict) -> dict:
    phases = {}
    for ph in prof.get("phase_breakdown") or []:
        phases[ph["phase"]] = {
            "total_ms": round(ph["total_ms"], 2),
            "share_pct": round(ph["share_pct"], 2),
            "max_ms": round(ph["max_ms"], 2),
            "count": ph["count"],
        }
    return {
        "exit_code": prof.get("exit_code"),
        "wall_time_ms": round(prof.get("wall_time_ms", 0.0), 2),
        "eval_time_ms": round(prof.get("eval_time_ms", 0.0), 2),
        "build_phase_wall_ms": round(prof.get("build_phase_wall_ms", 0.0), 2),
        "critical_path_ms": round(prof.get("critical_path_ms", 0.0), 2),
        "critical_path_source": prof.get("critical_path_source"),
        "total_drvs": prof.get("total_drvs", 0),
        "local_build_count": prof.get("local_build_count", 0),
        "cache_hit_count": prof.get("cache_hit_count", 0),
        "cache_hit_rate_pct": round(prof.get("cache_hit_rate_pct", 0.0), 2),
        "event_count": prof.get("event_count", 0),
        "dag_loaded": bool(prof.get("dag_loaded")),
        "dag_node_count": prof.get("dag_node_count", 0),
        "phases": phases,
        "anomalies": [
            {"code": a["code"], "severity": a["severity"], "title": a["title"], "evidence": a.get("evidence", "")}
            for a in (prof.get("anomalies") or [])
        ],
    }


def summarize_compare(diff: dict) -> dict:
    return {
        "verdict": diff.get("verdict"),
        "before_wall_time_ms": round(diff.get("before_wall_time_ms", 0.0), 2),
        "after_wall_time_ms": round(diff.get("after_wall_time_ms", 0.0), 2),
        "wall_time_delta_ms": round(diff.get("wall_time_delta_ms", 0.0), 2),
        "wall_time_delta_pct": round(diff.get("wall_time_delta_pct", 0.0), 2),
        "before_critical_path_ms": round(diff.get("before_critical_path_ms", 0.0), 2),
        "after_critical_path_ms": round(diff.get("after_critical_path_ms", 0.0), 2),
        "critical_path_delta_ms": round(diff.get("critical_path_delta_ms", 0.0), 2),
        "critical_path_delta_pct": round(diff.get("critical_path_delta_pct", 0.0), 2),
        "local_build_count_delta": diff.get("local_build_count_delta", 0),
        "cache_hit_count_delta": diff.get("cache_hit_count_delta", 0),
        "phase_deltas": diff.get("phase_deltas") or [],
    }


def compact_audit_root(audit_out: dict) -> dict:
    roots = set(audit_out.get("roots") or [])
    a = audit_out["audit"]
    root_findings = [
        {
            "rule_id": f["rule_id"],
            "severity": f["severity"],
            "drv_name": f["drv_name"],
            "fix_kind": f.get("fix_kind", ""),
            "evidence": f.get("evidence", ""),
            "message": f["message"],
        }
        for f in (a.get("findings") or [])
        if f["drv_path"] in roots
    ]
    tr = audit_out.get("trace") or {}
    local_traced = [
        {
            "rule_id": tf["finding"]["rule_id"],
            "scope": tf["scope"],
            "match_method": tf["match_method"],
            "drv_name": tf["finding"]["drv_name"],
            "file": os.path.basename(tf.get("file", "")),
            "line": tf.get("line", 0),
            "fix_kind": tf["finding"].get("fix_kind", ""),
        }
        for tf in (tr.get("traced") or [])
        if tf.get("scope") != "upstream"
    ]
    fp = audit_out.get("fix_plan") or {}
    patches = [
        {
            "file": os.path.basename(p["file"]),
            "scope": p["scope"],
            "fix_kinds": p["fix_kinds"],
            "parse_ok": p["parse_ok"],
            "idempotent": p["idempotent"],
            "diff": p["diff"],
        }
        for p in (fp.get("patches") or [])
    ]
    return {
        "root_drv": (audit_out.get("roots") or [""])[0],
        "inspect_ms": round(audit_out.get("inspect_ms", 0.0), 2),
        "audit_ms": round(audit_out.get("audit_ms", 0.0), 2),
        "total_drvs": a.get("total_drvs", 0),
        "total_findings": a.get("total_findings", 0),
        "auto_fixable": a.get("auto_fixable", 0),
        "by_rule": a.get("by_rule") or {},
        "root_findings": root_findings,
        "local_traced": local_traced,
        "planned_patches": patches,
    }


def run_dogfood_repos(helper: str) -> dict:
    """Part 1: Read-only plan audits + live nixperf .#default build profile."""
    results = {}

    # 1a. nixperf .#default plan audit + trace (with probe, full TopN)
    nixperf_default_top30 = run_json([
        helper, "plan-audit",
        "--installable", f"{REPO_ROOT}#default",
        "--workspace", str(REPO_ROOT),
        "--probe", "--top", "30",
    ])
    nixperf_full = run_json([
        helper, "plan-audit",
        "--installable", f"{REPO_ROOT}#default",
        "--workspace", str(REPO_ROOT),
        "--probe", "--top", "10000",
    ])
    root_drv = (nixperf_full.get("roots") or [""])[0]
    nixperf_root_traced = [
        {
            "rule_id": tf["finding"]["rule_id"],
            "scope": tf["scope"],
            "match_method": tf["match_method"],
            "file": tf.get("file", ""),
            "line": tf.get("line", 0),
            "message": tf["finding"]["message"],
        }
        for tf in (nixperf_full.get("trace", {}).get("traced") or [])
        if tf["finding"]["drv_path"] == root_drv
    ]

    # 1b. Live nixperf .#default build profile (--rebuild if already built in store)
    out_check = run_cmd(
        ["nix", "path-info", f"{REPO_ROOT}#default"], check=False
    )
    build_cmd = [
        helper, "build-profile",
        "--installable", f"{REPO_ROOT}#default",
        "--compact",
    ]
    if out_check.returncode == 0 and out_check.stdout.strip():
        build_cmd.extend(["--extra", "--rebuild"])
    nixperf_build = run_json(build_cmd)

    results["nixperf_default"] = {
        "root_drv": root_drv,
        "inspect_ms": round(nixperf_full["inspect_ms"], 2),
        "audit_ms": round(nixperf_full["audit_ms"], 2),
        "trace_ms": round(nixperf_full.get("trace_ms", 0.0), 2),
        "total_drvs": nixperf_full["audit"]["total_drvs"],
        "total_findings": nixperf_full["audit"]["total_findings"],
        "auto_fixable": nixperf_full["audit"]["auto_fixable"],
        "by_rule": nixperf_full["audit"]["by_rule"],
        "by_severity": nixperf_full["audit"]["by_severity"],
        "default_top30_root_visible": any(
            f["drv_path"] == root_drv for f in nixperf_default_top30["audit"]["findings"]
        ),
        "root_traced": nixperf_root_traced,
        "live_rebuild_profile": summarize_profile(nixperf_build),
    }

    # 1c. nixfiles home1 toplevel (read-only plan audit + dry-run trace/fix)
    nixfiles_dir = "/home/ryantm/p/nixfiles"
    if os.path.isdir(nixfiles_dir):
        nf_full = run_json([
            helper, "plan-audit",
            "--installable", f"{nixfiles_dir}#nixosConfigurations.home1.config.system.build.toplevel",
            "--workspace", nixfiles_dir,
            "--top", "10000",
        ])
        tr = nf_full.get("trace") or {}
        fp = nf_full.get("fix_plan") or {}
        results["nixfiles_home1"] = {
            "root_drv": (nf_full.get("roots") or [""])[0],
            "inspect_ms": round(nf_full["inspect_ms"], 2),
            "audit_ms": round(nf_full["audit_ms"], 2),
            "trace_ms": round(nf_full.get("trace_ms", 0.0), 2),
            "total_drvs": nf_full["audit"]["total_drvs"],
            "total_findings": nf_full["audit"]["total_findings"],
            "auto_fixable": nf_full["audit"]["auto_fixable"],
            "by_rule": nf_full["audit"]["by_rule"],
            "by_severity": nf_full["audit"]["by_severity"],
            "trace_scopes": {
                "user": tr.get("user_count", 0),
                "overlay": tr.get("overlay_count", 0),
                "upstream": tr.get("upstream_count", 0),
            },
            "local_traced": [
                {
                    "rule_id": tf["finding"]["rule_id"],
                    "scope": tf["scope"],
                    "match_method": tf["match_method"],
                    "drv_name": tf["finding"]["drv_name"],
                    "file": os.path.relpath(tf.get("file", ""), nixfiles_dir) if tf.get("file") else "",
                    "line": tf.get("line", 0),
                    "fix_kind": tf["finding"].get("fix_kind", ""),
                }
                for tf in (tr.get("traced") or [])
                if tf.get("scope") != "upstream"
            ],
            "dry_run_patches": [
                {
                    "file": os.path.relpath(p["file"], nixfiles_dir),
                    "scope": p["scope"],
                    "fix_kinds": p["fix_kinds"],
                    "parse_ok": p["parse_ok"],
                    "idempotent": p["idempotent"],
                    "diff": p["diff"],
                }
                for p in (fp.get("patches") or [])
            ],
        }

    # 1d. Sample upstream nixpkgs derivations (read-only plan audits)
    nixpkgs_dir = "/home/ryantm/p/nixpkgs"
    if os.path.isdir(nixpkgs_dir):
        pkgs_audit = {}
        for attr in ["hello", "jq", "cmake", "ripgrep"]:
            out = run_json([
                helper, "plan-audit",
                "--file", nixpkgs_dir,
                "--attr", attr,
                "--top", "10000",
            ])
            a = out["audit"]
            root = (out.get("roots") or [""])[0]
            pkgs_audit[attr] = {
                "root_drv": root,
                "inspect_ms": round(out["inspect_ms"], 2),
                "audit_ms": round(out["audit_ms"], 2),
                "total_drvs": a["total_drvs"],
                "total_findings": a["total_findings"],
                "auto_fixable": a["auto_fixable"],
                "by_rule": a["by_rule"],
                "root_findings": [
                    {"rule_id": f["rule_id"], "message": f["message"]}
                    for f in a["findings"] if f["drv_path"] == root
                ],
            }
        results["nixpkgs_samples"] = pkgs_audit

    return results


def run_case1_clean_source(helper: str, nixpkgs_path: str) -> dict:
    """Case 1 (BLD001): Unfiltered src = ./. vs lib.fileset.toSource on README.md edit."""
    src_case = HERE / "case1_clean_source"
    with tempfile.TemporaryDirectory(prefix="nixperf-case1-") as tmp:
        tmp_path = Path(tmp)
        work_before = tmp_path / "before_ws"
        work_after = tmp_path / "after_ws"
        shutil.copytree(src_case, work_before)
        shutil.copytree(src_case, work_after)
        # Keep only the respective nix file in each isolated workspace so AST trace is unambiguous
        (work_before / "after.nix").unlink()
        (work_after / "before.nix").unlink()

        before_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_before}/before.nix {{}}'
        after_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_after}/after.nix {{}}'

        # 1. Static plan audit + source-traced auto-fix dry-run
        audit_before = run_json([
            helper, "plan-audit", "--impure", "--expr", before_expr,
            "--workspace", str(work_before), "--probe", "--top", "10000",
        ])
        audit_after = run_json([
            helper, "plan-audit", "--impure", "--expr", after_expr,
            "--workspace", str(work_after), "--probe", "--top", "10000",
        ])

        # 2. VerifyDrvParity (before vs after)
        parity_drv = run_json([helper, "verify-parity", "--before", before_expr, "--after", after_expr])

        # 3. Cold build #1 (initial commit) via live buildprof.Run + AnalyzeLog verification
        before_drv_1 = nix_instantiate_expr(before_expr)
        after_drv_1 = nix_instantiate_expr(after_expr)
        prof_b1 = live_build_profile(helper, before_expr, tmp_path / "c1_b1.prof.json")
        prof_a1 = live_build_profile(helper, after_expr, tmp_path / "c1_a1.prof.json")
        out_b1 = nix_build_out_path(before_expr)
        out_a1 = nix_build_out_path(after_expr)

        # Also exercise offline `buildprof.AnalyzeLog` on a timestamp-captured internal-json log
        capture_timestamped_internal_json(after_expr, tmp_path / "c1_a1_offline.log", rebuild=True)
        prof_a1_offline = run_json([
            helper, "build-profile", "--from-log", str(tmp_path / "c1_a1_offline.log"),
            "--drv", after_drv_1, "--compact",
        ])

        hash_b1 = hash_store_tree(Path(out_b1))
        hash_a1 = hash_store_tree(Path(out_a1))
        stdout_b1 = run_cmd([f"{out_b1}/bin/hashcheck"]).stdout.strip()
        stdout_a1 = run_cmd([f"{out_a1}/bin/hashcheck"]).stdout.strip()

        # 4. Also test exact buildfix `lib.cleanSource ./.` patch on a README edit (friction test!)
        clean_src_nix = work_before / "clean.nix"
        clean_src_nix.write_text((work_before / "before.nix").read_text().replace("src = ./.;", "src = lib.cleanSource ./.;"))
        clean_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {clean_src_nix} {{}}'
        clean_drv_1 = nix_instantiate_expr(clean_expr)

        # 5. Simulate routine documentation edit (README.md + docs/architecture.md)
        for ws in (work_before, work_after):
            with open(ws / "README.md", "a") as fh:
                fh.write("\n## Changelog\n- Updated documentation example.\n")
            with open(ws / "docs" / "architecture.md", "a") as fh:
                fh.write("\n- Clarified build graph diagram.\n")

        # 6. Post-docs-edit build #2 via live buildprof.Run
        before_drv_2 = nix_instantiate_expr(before_expr)
        after_drv_2 = nix_instantiate_expr(after_expr)
        clean_drv_2 = nix_instantiate_expr(clean_expr)

        prof_b2_path = tmp_path / "c1_b2.prof.json"
        prof_a2_path = tmp_path / "c1_a2.prof.json"
        prof_b2 = live_build_profile(helper, before_expr, prof_b2_path)
        prof_a2 = live_build_profile(helper, after_expr, prof_a2_path)
        out_b2 = nix_build_out_path(before_expr)
        out_a2 = nix_build_out_path(after_expr)
        cmp_post_edit = run_json([helper, "compare", str(prof_b2_path), str(prof_a2_path)])

        hash_b2 = hash_store_tree(Path(out_b2))
        hash_a2 = hash_store_tree(Path(out_a2))
        stdout_b2 = run_cmd([f"{out_b2}/bin/hashcheck"]).stdout.strip()
        stdout_a2 = run_cmd([f"{out_a2}/bin/hashcheck"]).stdout.strip()

        return {
            "rule": "BLD001",
            "title": "Cache-Busting Unfiltered src = ./. vs lib.fileset.toSource",
            "audit_before": compact_audit_root(audit_before),
            "audit_after": compact_audit_root(audit_after),
            "drv_parity": {
                "passed": parity_drv["passed"],
                "name_match": parity_drv["parity"]["name_match"],
                "outputs_match": parity_drv["parity"]["outputs_match"],
                "system_match": parity_drv["parity"]["system_match"],
                "input_srcs_removed": len(parity_drv["parity"].get("input_srcs_removed") or []),
                "input_srcs_added": len(parity_drv["parity"].get("input_srcs_added") or []),
            },
            "cache_invalidation_test": {
                "before_drv_initial": before_drv_1,
                "before_drv_after_readme_edit": before_drv_2,
                "before_drv_unchanged": before_drv_1 == before_drv_2,
                "clean_source_drv_initial": clean_drv_1,
                "clean_source_drv_after_readme_edit": clean_drv_2,
                "clean_source_drv_unchanged_on_readme_edit": clean_drv_1 == clean_drv_2,
                "after_fileset_drv_initial": after_drv_1,
                "after_fileset_drv_after_readme_edit": after_drv_2,
                "after_fileset_drv_unchanged": after_drv_1 == after_drv_2,
            },
            "cold_build_before": summarize_profile(prof_b1),
            "cold_build_after": summarize_profile(prof_a1),
            "offline_analyze_log_check": summarize_profile(prof_a1_offline),
            "post_readme_edit_before": summarize_profile(prof_b2),
            "post_readme_edit_after": summarize_profile(prof_a2),
            "compare_post_readme_edit": summarize_compare(cmp_post_edit),
            "output_parity": {
                "before_sha256": hash_b1["tree_sha256"],
                "after_sha256": hash_a1["tree_sha256"],
                "post_edit_before_sha256": hash_b2["tree_sha256"],
                "post_edit_after_sha256": hash_a2["tree_sha256"],
                "byte_for_byte_identical": (
                    hash_b1["tree_sha256"] == hash_a1["tree_sha256"] == hash_b2["tree_sha256"] == hash_a2["tree_sha256"]
                ),
                "before_stdout": stdout_b1,
                "after_stdout": stdout_a1,
                "stdout_identical": stdout_b1 == stdout_a1 == stdout_b2 == stdout_a2,
            },
        }


def run_case2_parallel_build(helper: str, nixpkgs_path: str, runs: int) -> dict:
    """Case 2 (BLD005): Missing enableParallelBuilding = true on 20-TU C project."""
    src_case = HERE / "case2_parallel_build"
    with tempfile.TemporaryDirectory(prefix="nixperf-case2-") as tmp:
        tmp_path = Path(tmp)
        work_before = tmp_path / "before_ws"
        work_after = tmp_path / "after_ws"
        shutil.copytree(src_case, work_before)
        shutil.copytree(src_case, work_after)
        (work_before / "after.nix").unlink()
        (work_after / "before.nix").unlink()

        before_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_before}/before.nix {{}}'
        after_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_after}/after.nix {{}}'

        # 1. Static plan audit + source-traced auto-fix dry-run
        audit_before = run_json([
            helper, "plan-audit", "--impure", "--expr", before_expr,
            "--workspace", str(work_before), "--probe", "--top", "10000",
        ])
        audit_after = run_json([
            helper, "plan-audit", "--impure", "--expr", after_expr,
            "--workspace", str(work_after), "--probe", "--top", "10000",
        ])

        # 2. VerifyDrvParity
        parity_drv = run_json([helper, "verify-parity", "--before", before_expr, "--after", after_expr])

        before_drv = nix_instantiate_expr(before_expr)
        after_drv = nix_instantiate_expr(after_expr)

        # Ensure both exist in store once before --rebuild trials (so --rebuild always compiles fresh!)
        out_b = nix_build_out_path(before_expr)
        out_a = nix_build_out_path(after_expr)

        before_runs = []
        after_runs = []
        for i in range(runs):
            b_prof_path = tmp_path / f"c2_b_{i}.prof.json"
            a_prof_path = tmp_path / f"c2_a_{i}.prof.json"
            pb = live_build_profile(helper, before_expr, b_prof_path, rebuild=True)
            pa = live_build_profile(helper, after_expr, a_prof_path, rebuild=True)
            before_runs.append((pb["wall_time_ms"], b_prof_path, pb))
            after_runs.append((pa["wall_time_ms"], a_prof_path, pa))

        # Pick median runs for buildprof.CompareBuilds
        before_runs.sort(key=lambda x: x[0])
        after_runs.sort(key=lambda x: x[0])
        med_idx = runs // 2
        _, med_b_path, med_b_prof = before_runs[med_idx]
        _, med_a_path, med_a_prof = after_runs[med_idx]

        cmp_med = run_json([helper, "compare", str(med_b_path), str(med_a_path)])

        hash_b = hash_store_tree(Path(out_b))
        hash_a = hash_store_tree(Path(out_a))
        stdout_b = run_cmd([f"{out_b}/bin/parallel-bench"]).stdout.strip()
        stdout_a = run_cmd([f"{out_a}/bin/parallel-bench"]).stdout.strip()

        b_walls = [round(x[0], 2) for x in before_runs]
        a_walls = [round(x[0], 2) for x in after_runs]
        b_bp = [round(summarize_profile(x[2])["phases"].get("buildPhase", {}).get("total_ms", 0.0), 2) for x in before_runs]
        a_bp = [round(summarize_profile(x[2])["phases"].get("buildPhase", {}).get("total_ms", 0.0), 2) for x in after_runs]
        wall_speedup = round(statistics.median(b_walls) / max(statistics.median(a_walls), 0.01), 2)
        bp_speedup = round(statistics.median(b_bp) / max(statistics.median(a_bp), 0.01), 2)

        return {
            "rule": "BLD005",
            "title": "Missing enableParallelBuilding = true on 20-TU C Project",
            "translation_units": 20,
            "host_cores": os.cpu_count(),
            "runs": runs,
            "audit_before": compact_audit_root(audit_before),
            "audit_after": compact_audit_root(audit_after),
            "drv_parity": {
                "passed": parity_drv["passed"],
                "name_match": parity_drv["parity"]["name_match"],
                "outputs_match": parity_drv["parity"]["outputs_match"],
                "system_match": parity_drv["parity"]["system_match"],
                "env_added": parity_drv["parity"].get("env_added") or [],
                "env_removed": parity_drv["parity"].get("env_removed") or [],
            },
            "before_wall_runs_ms": b_walls,
            "after_wall_runs_ms": a_walls,
            "before_buildphase_runs_ms": b_bp,
            "after_buildphase_runs_ms": a_bp,
            "wall_speedup_x": wall_speedup,
            "buildphase_speedup_x": bp_speedup,
            "median_before": summarize_profile(med_b_prof),
            "median_after": summarize_profile(med_a_prof),
            "compare_median": summarize_compare(cmp_med),
            "output_parity": {
                "before_sha256": hash_b["tree_sha256"],
                "after_sha256": hash_a["tree_sha256"],
                "byte_for_byte_identical": hash_b["tree_sha256"] == hash_a["tree_sha256"],
                "before_stdout": stdout_b,
                "after_stdout": stdout_a,
                "stdout_identical": stdout_b == stdout_a,
            },
        }


def run_case3_stdenv_nocc(helper: str, nixpkgs_path: str, runs: int) -> dict:
    """Case 3 (BLD006): Unnecessary full stdenv -> stdenvNoCC."""
    src_case = HERE / "case3_stdenv_nocc"
    with tempfile.TemporaryDirectory(prefix="nixperf-case3-") as tmp:
        tmp_path = Path(tmp)
        work_before = tmp_path / "before_ws"
        work_after = tmp_path / "after_ws"
        shutil.copytree(src_case, work_before)
        shutil.copytree(src_case, work_after)
        (work_before / "after.nix").unlink()
        (work_after / "before.nix").unlink()

        before_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_before}/before.nix {{}}'
        after_expr = f'let pkgs = import {nixpkgs_path} {{}}; in pkgs.callPackage {work_after}/after.nix {{}}'

        # 1. Static plan audit + source-traced auto-fix dry-run
        audit_before = run_json([
            helper, "plan-audit", "--impure", "--expr", before_expr,
            "--workspace", str(work_before), "--probe", "--top", "10000",
        ])
        audit_after = run_json([
            helper, "plan-audit", "--impure", "--expr", after_expr,
            "--workspace", str(work_after), "--probe", "--top", "10000",
        ])

        # 2. VerifyDrvParity
        parity_drv = run_json([helper, "verify-parity", "--before", before_expr, "--after", after_expr])

        # 3. Realized stdenv build-dependency closure size (before vs after)
        stdenv_full_path = run_cmd([
            "nix", "build", "--impure", "--no-link", "--print-out-paths",
            "--expr", f'(import {nixpkgs_path} {{}}).stdenv',
        ]).stdout.strip().splitlines()[0]
        stdenv_nocc_path = run_cmd([
            "nix", "build", "--impure", "--no-link", "--print-out-paths",
            "--expr", f'(import {nixpkgs_path} {{}}).stdenvNoCC',
        ]).stdout.strip().splitlines()[0]
        full_paths, full_bytes = nix_closure_size_bytes(stdenv_full_path)
        nocc_paths, nocc_bytes = nix_closure_size_bytes(stdenv_nocc_path)
        full_ref_names = {
            os.path.basename(p).split("-", 1)[1]
            for p in run_cmd(["nix-store", "-qR", stdenv_full_path]).stdout.splitlines()
            if "-" in os.path.basename(p)
        }
        nocc_ref_names = {
            os.path.basename(p).split("-", 1)[1]
            for p in run_cmd(["nix-store", "-qR", stdenv_nocc_path]).stdout.splitlines()
            if "-" in os.path.basename(p)
        }
        dropped_store_paths = sorted(p for p in (full_ref_names - nocc_ref_names) if p != "stdenv-linux")

        before_drv = nix_instantiate_expr(before_expr)
        after_drv = nix_instantiate_expr(after_expr)

        # Ensure initial build succeeds
        out_b = nix_build_out_path(before_expr)
        out_a = nix_build_out_path(after_expr)

        before_runs = []
        after_runs = []
        for i in range(runs):
            b_prof_path = tmp_path / f"c3_b_{i}.prof.json"
            a_prof_path = tmp_path / f"c3_a_{i}.prof.json"
            pb = live_build_profile(helper, before_expr, b_prof_path, rebuild=True)
            pa = live_build_profile(helper, after_expr, a_prof_path, rebuild=True)
            before_runs.append((pb["wall_time_ms"], b_prof_path, pb))
            after_runs.append((pa["wall_time_ms"], a_prof_path, pa))

        before_runs.sort(key=lambda x: x[0])
        after_runs.sort(key=lambda x: x[0])
        med_idx = runs // 2
        _, med_b_path, med_b_prof = before_runs[med_idx]
        _, med_a_path, med_a_prof = after_runs[med_idx]
        cmp_med = run_json([helper, "compare", str(med_b_path), str(med_a_path)])

        hash_b = hash_store_tree(Path(out_b))
        hash_a = hash_store_tree(Path(out_a))
        stdout_b = run_cmd([f"{out_b}/bin/bundle-info"]).stdout.strip()
        stdout_a = run_cmd([f"{out_a}/bin/bundle-info"]).stdout.strip()

        before_drvs = audit_before["audit"]["total_drvs"]
        after_drvs = audit_after["audit"]["total_drvs"]
        drv_reduction_pct = round((before_drvs - after_drvs) / max(before_drvs, 1) * 100.0, 2)
        size_reduction_pct = round((full_bytes - nocc_bytes) / max(full_bytes, 1) * 100.0, 2)

        b_walls = [round(x[0], 2) for x in before_runs]
        a_walls = [round(x[0], 2) for x in after_runs]

        return {
            "rule": "BLD006",
            "title": "Unnecessary Full stdenv -> stdenvNoCC on Script & Asset Package",
            "runs": runs,
            "audit_before": compact_audit_root(audit_before),
            "audit_after": compact_audit_root(audit_after),
            "drv_parity": {
                "passed": parity_drv["passed"],
                "name_match": parity_drv["parity"]["name_match"],
                "outputs_match": parity_drv["parity"]["outputs_match"],
                "system_match": parity_drv["parity"]["system_match"],
                "input_drvs_removed": [os.path.basename(p) for p in (parity_drv["parity"].get("input_drvs_removed") or [])],
                "input_drvs_added": [os.path.basename(p) for p in (parity_drv["parity"].get("input_drvs_added") or [])],
            },
            "closure_comparison": {
                "before_total_drvs": before_drvs,
                "after_total_drvs": after_drvs,
                "drvs_removed": before_drvs - after_drvs,
                "drvs_reduction_pct": drv_reduction_pct,
                "stdenv_full_store_paths": full_paths,
                "stdenv_nocc_store_paths": nocc_paths,
                "stdenv_full_closure_bytes": full_bytes,
                "stdenv_nocc_closure_bytes": nocc_bytes,
                "stdenv_full_closure_mib": round(full_bytes / (1024 * 1024), 2),
                "stdenv_nocc_closure_mib": round(nocc_bytes / (1024 * 1024), 2),
                "stdenv_closure_saved_mib": round((full_bytes - nocc_bytes) / (1024 * 1024), 2),
                "stdenv_closure_reduction_pct": size_reduction_pct,
                "dropped_store_paths": dropped_store_paths,
            },
            "before_wall_runs_ms": b_walls,
            "after_wall_runs_ms": a_walls,
            "median_before": summarize_profile(med_b_prof),
            "median_after": summarize_profile(med_a_prof),
            "compare_median": summarize_compare(cmp_med),
            "output_parity": {
                "before_sha256": hash_b["tree_sha256"],
                "after_sha256": hash_a["tree_sha256"],
                "file_count": hash_b["file_count"],
                "byte_for_byte_identical": hash_b["tree_sha256"] == hash_a["tree_sha256"],
                "before_stdout": stdout_b,
                "after_stdout": stdout_a,
                "stdout_identical": stdout_b == stdout_a,
            },
        }


def main():
    ap = argparse.ArgumentParser(description="Run Wave 13 Nix build dogfooding & verified benchmarks")
    ap.add_argument("--helper", default="/tmp/nixperf-build-dogfood", help="Path to nixperf build dogfood helper binary")
    ap.add_argument("--runs", type=int, default=3, help="Number of timed rebuild runs for Case 2 & Case 3")
    ap.add_argument("--out", default=str(HERE / "results.json"), help="Output JSON summary path")
    args = ap.parse_args()

    nixpkgs_path = resolve_nixpkgs_path()
    nix_ver = run_cmd(["nix", "--version"]).stdout.strip()

    report = {
        "environment": {
            "host": platform.platform(),
            "cpu_cores": os.cpu_count(),
            "nix_version": nix_ver,
            "nixpkgs_store_path": nixpkgs_path,
            "runs": args.runs,
        },
        "dogfood_repos": run_dogfood_repos(args.helper),
        "benchmarks": {
            "case1_bld001_clean_source": run_case1_clean_source(args.helper, nixpkgs_path),
            "case2_bld005_parallel_build": run_case2_parallel_build(args.helper, nixpkgs_path, args.runs),
            "case3_bld006_stdenv_nocc": run_case3_stdenv_nocc(args.helper, nixpkgs_path, args.runs),
        },
    }

    out_path = Path(args.out)
    out_text = json.dumps(report, indent=2) + "\n"
    out_path.write_text(out_text)
    print(f"Wrote {out_path} ({len(out_text)} bytes)")


if __name__ == "__main__":
    main()
