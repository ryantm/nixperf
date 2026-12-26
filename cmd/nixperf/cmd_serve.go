package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/ryantm/nixperf/internal/lsp"
	"github.com/ryantm/nixperf/internal/mcp"
)

func printServeUsage() {
	fmt.Fprint(os.Stderr, `Usage: nixperf serve <mcp|lsp> [flags]

Starts an interactive stdio protocol server for AI coding agents or editors.

Servers:
  mcp    Model Context Protocol (MCP) JSON-RPC 2.0 server over stdin/stdout
  lsp    Nix Performance Language Server (LSP 3.17) over stdin/stdout

Examples:
  nixperf serve mcp
  nixperf serve lsp -target both
  nixperf serve mcp -h
`)
}

func cmdServe(args []string) int {
	if len(args) == 0 {
		printServeUsage()
		return 2
	}
	switch args[0] {
	case "mcp":
		return cmdMCP(args[1:])
	case "lsp":
		return cmdLSP(args[1:])
	case "-h", "--help", "help":
		printServeUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "nixperf serve: unknown server %q (expected mcp or lsp)\n\n", args[0])
		printServeUsage()
		return 2
	}
}

func cmdMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "Print MCP server version and protocol version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf serve mcp [flags]\n       nixperf mcp [flags]\n\nStarts the nixperf Model Context Protocol (MCP) JSON-RPC 2.0 server on stdin/stdout.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if *showVersion {
		fmt.Printf("nixperf mcp %s (protocol %s)\n", version, mcp.ProtocolVersion)
		return 0
	}
	if err := mcp.RunStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf mcp: %v\n", err)
		return 2
	}
	return 0
}

func cmdLSP(args []string) int {
	fs := flag.NewFlagSet("lsp", flag.ContinueOnError)
	target := fs.String("target", "nix", "E-Graph cost model target for hover & code actions: nix, iets, or both")
	showVersion := fs.Bool("version", false, "Print LSP server version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf serve lsp [flags]\n       nixperf lsp [flags]\n\nStarts the nixperf Language Server Protocol (LSP 3.17) server on stdin/stdout.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if *showVersion {
		fmt.Printf("nixperf lsp %s\n", version)
		return 0
	}
	normTarget, err := validateTarget("target", *target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lsp: %v\n", err)
		return 2
	}
	if err := lsp.RunStdioWithOptions(context.Background(), os.Stdin, os.Stdout, lsp.Options{
		Target:  normTarget,
		Version: version,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lsp: %v\n", err)
		return 2
	}
	return 0
}
