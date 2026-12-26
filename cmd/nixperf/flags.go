package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// expandExtraArgs expands repeatable extra-argument flags (such as -nix-args
// and -iets-args) into individual CLI tokens, supporting both repeatable flags
// and space-separated strings (with basic single/double quote preservation).
func expandExtraArgs(vals []string) []string {
	var out []string
	for _, raw := range vals {
		out = append(out, splitShellArgs(raw)...)
	}
	return out
}

func splitShellArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote byte
	escaped := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			inToken = true
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			inToken = true
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(s) {
				escaped = true
				inToken = true
			} else {
				cur.WriteByte(c)
				inToken = true
			}
		case '\'', '"':
			quote = c
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// splitPassthroughArgs splits CLI arguments at the first "--" separator into
// flag arguments and extra Nix passthrough arguments.
func splitPassthroughArgs(args []string) (flagArgs []string, extraNixArgs []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// parseFlags parses a FlagSet with standard nixperf exit codes:
// 0 on -h/--help, 2 on invalid flags.
func parseFlags(fs *flag.FlagSet, args []string) (exitCode int, ok bool) {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0, false
		}
		return 2, false
	}
	return 0, true
}

// extractInstallable extracts an optional positional installable and appends
// any remaining positional arguments ahead of extraNix.
func extractInstallable(posArgs []string, extraNix []string) (installable string, mergedExtra []string) {
	if len(posArgs) == 0 {
		return "", extraNix
	}
	installable = posArgs[0]
	if len(posArgs) > 1 {
		mergedExtra = append(append([]string{}, posArgs[1:]...), extraNix...)
		return installable, mergedExtra
	}
	return installable, extraNix
}

// validateEvaluator normalizes and validates -evaluator ("nix" or "iets").
func validateEvaluator(ev string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(ev))
	switch norm {
	case "", "nix":
		return "nix", nil
	case "iets":
		return "iets", nil
	default:
		return "", fmt.Errorf("invalid -evaluator %q (expected nix or iets)", ev)
	}
}

// validateTarget normalizes and validates an E-Graph cost model target ("nix", "iets", or "both").
func validateTarget(flagName, target string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(target))
	switch norm {
	case "", "nix", "iets", "both":
		return norm, nil
	default:
		return "", fmt.Errorf("invalid -%s %q (expected nix, iets, or both)", flagName, target)
	}
}

// parseSizeList parses a comma-separated list of strictly positive integers
// (used by complexity -sizes and scale -workers).
func parseSizeList(raw, label string) ([]int, error) {
	var vals []int
	for _, tok := range strings.Split(raw, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		v, err := strconv.Atoi(tok)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("invalid %s %q", label, tok)
		}
		vals = append(vals, v)
	}
	if len(vals) == 0 {
		return nil, fmt.Errorf("must specify at least one positive integer for %s", label)
	}
	return vals, nil
}

// writeOutput writes content to outPath if non-empty, or stdout otherwise.
func writeOutput(outPath, content string) error {
	return writeOutputBytes(outPath, []byte(content))
}

// writeOutputBytes writes raw bytes to outPath if non-empty, or stdout otherwise.
func writeOutputBytes(outPath string, data []byte) error {
	if outPath == "" {
		_, err := os.Stdout.Write(data)
		return err
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	return nil
}

// looksLikeSizeList reports whether s looks like a comma-separated list of
// positive integers (e.g. "1,2,4" or "4"), used for optional `profile -scale 1,2,4`.
func looksLikeSizeList(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r == ',' {
			continue
		}
		return false
	}
	return hasDigit
}

func isKnownValueFlag(tok string) bool {
	switch strings.TrimLeft(tok, "-") {
	case "expr", "file", "attr", "evaluator", "profile-mode", "format", "out",
		"json-out", "save-raw", "save-baseline", "superopt-target", "lint-path",
		"sizes", "workers", "good", "bad", "metric", "repo", "eval-expr",
		"eval-file", "eval-attr", "target", "config", "preset", "profile",
		"new-from-rev", "fail-on", "min-severity", "enable", "disable", "exclude",
		"color", "prelude", "cache-dir", "watch-interval", "drv", "dump-dir",
		"blast-radius", "bloat-kb", "top", "max-nodes", "nix-args", "iets-args",
		"from-log", "workspace", "max-jobs", "cores", "timeout":
		return true
	default:
		return false
	}
}

// extractModeFlag detects a mode-switching flag (such as -scale, -duel, -autotune,
// or -bisect) before "--" and returns the remaining arguments for delegation.
// When -flag=false or -flag=0 is passed explicitly, enabled is false and args
// are returned untouched for normal flag parsing.
func extractModeFlag(args []string, flagName string, acceptPositionalValue func(string) bool) (enabled bool, inlineVal string, rest []string) {
	short := "-" + flagName
	long := "--" + flagName
	shortEq := short + "="
	longEq := long + "="

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if i > 0 && strings.HasPrefix(args[i-1], "-") && !strings.Contains(args[i-1], "=") && isKnownValueFlag(args[i-1]) {
			continue
		}
		if a == short || a == long {
			rest = make([]string, 0, len(args)-1)
			rest = append(rest, args[:i]...)
			skip := i + 1
			if acceptPositionalValue != nil && skip < len(args) && args[skip] != "--" && acceptPositionalValue(args[skip]) {
				inlineVal = args[skip]
				skip++
			}
			rest = append(rest, args[skip:]...)
			return true, inlineVal, rest
		}
		var val string
		var matchedEq bool
		if strings.HasPrefix(a, shortEq) {
			val = a[len(shortEq):]
			matchedEq = true
		} else if strings.HasPrefix(a, longEq) {
			val = a[len(longEq):]
			matchedEq = true
		}
		if matchedEq {
			lower := strings.ToLower(strings.TrimSpace(val))
			if lower == "false" || lower == "0" {
				return false, "", args
			}
			if lower != "true" && lower != "1" && acceptPositionalValue == nil {
				// Reject invalid boolean values via normal FlagSet parsing.
				return false, "", args
			}
			rest = make([]string, 0, len(args)-1)
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+1:]...)
			if lower == "true" || lower == "1" {
				return true, "", rest
			}
			return true, val, rest
		}
	}
	return false, "", args
}
