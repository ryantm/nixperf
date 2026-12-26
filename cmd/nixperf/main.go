package main

import (
	"fmt"
	"os"
)

const version = "0.1.0"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	switch args[0] {
	// Core Workflow
	case "lint":
		return cmdLint(args[1:])
	case "profile":
		return cmdProfile(args[1:])
	case "build":
		return cmdBuild(args[1:])
	case "optimize":
		return cmdOptimize(args[1:])
	case "compare":
		return cmdCompare(args[1:])
	case "complexity":
		return cmdComplexity(args[1:])

	// Inspect & Fix
	case "superopt":
		return cmdSuperopt(args[1:])
	case "refactor":
		return cmdRefactor(args[1:])
	case "graph":
		return cmdGraph(args[1:])
	case "closure":
		return cmdClosure(args[1:])

	// Editor, Agent & Reference
	case "serve":
		return cmdServe(args[1:])
	case "rules":
		return cmdRules(args[1:])
	case "version", "-v", "--version":
		fmt.Printf("nixperf %s\n", version)
		return 0

	// Backwards-compatible standalone aliases
	case "scale":
		return cmdScale(args[1:])
	case "duel":
		return cmdDuel(args[1:])
	case "bisect":
		return cmdBisect(args[1:])
	case "autotune":
		return cmdAutotune(args[1:])
	case "mcp":
		return cmdMCP(args[1:])
	case "lsp":
		return cmdLSP(args[1:])
	case "cost":
		return cmdCost(args[1:])

	case "help", "-h", "--help":
		return cmdHelp(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "nixperf: unknown subcommand %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func cmdHelp(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	target := args[0]
	switch target {
	case "help", "-h", "--help":
		printUsage()
		return 0
	case "version", "-v", "--version":
		fmt.Fprint(os.Stderr, "Usage: nixperf version\n\nPrint the nixperf version.\n")
		return 0
	case "serve":
		if len(args) > 1 {
			return cmdServe(append([]string{args[1], "-h"}, args[2:]...))
		}
		return cmdServe([]string{"-h"})
	case "lint", "profile", "build", "optimize", "compare", "complexity",
		"superopt", "refactor", "graph", "closure", "rules",
		"scale", "duel", "bisect", "autotune", "mcp", "lsp", "cost":
		return run([]string{target, "-h"})
	default:
		fmt.Fprintf(os.Stderr, "nixperf help: unknown command %q\n\n", target)
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Print(`nixperf — Nix evaluation profiler, LLM trace generator, and fast pathological-pattern linter

Usage:
  nixperf <command> [flags] [args...]

Core Workflow:
  lint        Static linter & auto-fixer (nixperf.toml, presets, -cache, -watch, -diff-only, -profile PGO)
  profile     Profile Nix/iets eval (time, RSS, -live, -dual, NixOS options, flamegraphs/pprof, -scale)
  build       Profile Nix builds (critical path, phases, BRT001-008) & -plan-only BLD001-014 audit/fix
  optimize    Combined profile + lint + E-Graph superopt (-superopt) & parity-verified -autotune
  compare     Diff two eval/build profile JSONs with regression gates & HTML diff, or nix vs iets -duel
  complexity  Empirical Big-O profiler, static symbolic -static cost, library -hunt & git -bisect

Inspect & Fix:
  superopt    E-Graph equality-saturation superoptimizer with calibrated Nix/iets cost models & verification
  refactor    Whole-file structural hoisting (PERF112/228/229) & advisory flake.lock .follows audit
  graph       Whole-program static Nix dependency graph, blame chains, diamonds & Mermaid export
  closure     Derivation (.drv) closure bloat, critical-path depth & rebuild blast-radius simulator

Editor, Agent & Reference:
  serve       Start stdio servers for AI agents & editors: 'nixperf serve mcp' or 'nixperf serve lsp'
  rules       List and document all pathological Nix lint rules
  version     Print nixperf version

Help & Aliases:
  Run 'nixperf help <command>' or 'nixperf <command> -h' for command-specific flags and examples.
  Standalone aliases 'scale', 'duel', 'bisect', 'autotune', 'cost', 'mcp', and 'lsp' remain supported.
`)
}
