package lint

import (
	"bytes"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// LineRange represents an inclusive 1-based line interval [Start, End].
type LineRange struct {
	Start int
	End   int
}

// ParseUnifiedDiffChangedLines parses unified diff text (such as `git diff -U0`)
// and returns the changed/added inclusive 1-based line intervals in the new file
// keyed by canonical slash-separated repo-relative path.
// Pure-deletion hunks (`+N,0`) produce no changed lines in the new file.
// Tracks per-hunk old/new line counts so added Nix lines starting with `++ `
// (encoded as `+++ ` in unified diff) are never misparsed as file headers.
func ParseUnifiedDiffChangedLines(diffText string) map[string][]LineRange {
	changed := make(map[string][]LineRange)
	var currentFile string
	remOld, remNew := 0, 0

	lines := strings.Split(diffText, "\n")
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")

		// `diff --git ` never starts with '+', '-', or ' ', so it always starts a new file section.
		if strings.HasPrefix(line, "diff --git ") {
			currentFile = ""
			remOld, remNew = 0, 0
			continue
		}

		// While inside a hunk body, consume '+', '-', ' ', and "\ No newline" lines so an added
		// unindented Nix `++ [ ... ]` line (rendered as `+++ [ ... ]`) cannot clobber currentFile.
		if remOld > 0 || remNew > 0 {
			if strings.HasPrefix(line, "+") && remNew > 0 {
				remNew--
				continue
			}
			if strings.HasPrefix(line, "-") && remOld > 0 {
				remOld--
				continue
			}
			if strings.HasPrefix(line, " ") && remOld > 0 && remNew > 0 {
				remOld--
				remNew--
				continue
			}
			if strings.HasPrefix(line, `\`) {
				continue
			}
			// Any other line (e.g. next `@@ ` in a header-only fixture) exits the hunk body.
			remOld, remNew = 0, 0
		}

		if strings.HasPrefix(line, "+++ ") {
			target := strings.TrimPrefix(line, "+++ ")
			// Strip optional timestamp after tab (standard unified diff format).
			if tab := strings.IndexByte(target, '\t'); tab >= 0 {
				target = target[:tab]
			}
			target = unquoteDiffPath(strings.TrimSpace(target))
			if target == "/dev/null" || target == "" {
				currentFile = ""
				continue
			}
			if strings.HasPrefix(target, "b/") {
				target = strings.TrimPrefix(target, "b/")
			}
			currentFile = cleanRepoRelPath(target)
			continue
		}
		if currentFile == "" || !strings.HasPrefix(line, "@@ ") {
			continue
		}
		if r, oldCount, newCount, ok := parseHunkHeader(line); ok {
			remOld = oldCount
			remNew = newCount
			if newCount > 0 {
				changed[currentFile] = append(changed[currentFile], r)
			}
		}
	}
	return changed
}

// parseHunkHeader extracts the old/new line counts and the new-file LineRange from a unified diff header:
//
//	@@ -oldStart[,oldCount] +newStart[,newCount] @@ optional context
func parseHunkHeader(header string) (newRange LineRange, oldCount, newCount int, ok bool) {
	rest := strings.TrimPrefix(header, "@@ ")
	endIdx := strings.Index(rest, " @@")
	if endIdx < 0 {
		return LineRange{}, 0, 0, false
	}
	meta := strings.TrimSpace(rest[:endIdx])
	hasNew := false
	for _, tok := range strings.Fields(meta) {
		switch {
		case strings.HasPrefix(tok, "-"):
			_, countStr, hasComma := strings.Cut(tok[1:], ",")
			oldCount = 1
			if hasComma {
				c, err := strconv.Atoi(countStr)
				if err != nil || c < 0 {
					return LineRange{}, 0, 0, false
				}
				oldCount = c
			}
		case strings.HasPrefix(tok, "+"):
			startStr, countStr, hasComma := strings.Cut(tok[1:], ",")
			start, err := strconv.Atoi(startStr)
			if err != nil || start < 0 {
				return LineRange{}, 0, 0, false
			}
			newCount = 1
			if hasComma {
				c, err := strconv.Atoi(countStr)
				if err != nil || c < 0 {
					return LineRange{}, 0, 0, false
				}
				newCount = c
			}
			if newCount > 0 && start > 0 {
				newRange = LineRange{Start: start, End: start + newCount - 1}
			}
			hasNew = true
		}
	}
	if !hasNew {
		return LineRange{}, 0, 0, false
	}
	return newRange, oldCount, newCount, true
}

func unquoteDiffPath(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if uq, err := strconv.Unquote(s); err == nil {
			return uq
		}
	}
	return s
}

func cleanRepoRelPath(p string) string {
	s := filepath.ToSlash(strings.TrimSpace(p))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." {
		return ""
	}
	return path.Clean(s)
}

// FilterByGitDiff retains only diagnostics whose [Line, EndLine] interval intersects
// lines modified in `git diff -U0 <baseRev>` (or `git diff -U0 HEAD` plus untracked
// new .nix files when baseRev == "").
func FilterByGitDiff(repoDir, baseRev string, diags []Diagnostic) ([]Diagnostic, error) {
	if repoDir == "" {
		repoDir = "."
	}
	topLevel, err := gitTopLevel(repoDir)
	if err != nil {
		return nil, fmt.Errorf("git diff filter: %w", err)
	}
	absRepoDir, _ := filepath.Abs(repoDir)
	if resolved, err := filepath.EvalSymlinks(absRepoDir); err == nil {
		absRepoDir = resolved
	}

	var diffText string
	untrackedNix := make(map[string]bool)

	if strings.TrimSpace(baseRev) != "" {
		out, err := runGit(topLevel, "-c", "diff.noprefix=false", "-c", "core.quotepath=false",
			"diff", "--no-ext-diff", "--no-color", "-U0", baseRev, "--")
		if err != nil {
			return nil, fmt.Errorf("git diff -U0 %s: %w", baseRev, err)
		}
		diffText = out
	} else {
		// Working tree mode: diff against HEAD (if HEAD exists) + staged + untracked .nix files.
		if _, headErr := runGit(topLevel, "rev-parse", "--verify", "HEAD"); headErr == nil {
			out, err := runGit(topLevel, "-c", "diff.noprefix=false", "-c", "core.quotepath=false",
				"diff", "--no-ext-diff", "--no-color", "-U0", "HEAD", "--")
			if err != nil {
				return nil, fmt.Errorf("git diff -U0 HEAD: %w", err)
			}
			diffText = out
		} else {
			// Unborn HEAD (fresh repository with no commits yet): include staged diff.
			out, err := runGit(topLevel, "-c", "diff.noprefix=false", "-c", "core.quotepath=false",
				"diff", "--no-ext-diff", "--no-color", "-U0", "--cached", "--")
			if err == nil {
				diffText = out
			}
		}

		// Collect untracked non-ignored .nix files so newly added files are fully linted.
		lsOut, err := runGit(topLevel, "-c", "core.quotepath=false", "ls-files", "--others", "--exclude-standard", "-z")
		if err == nil && lsOut != "" {
			for _, f := range strings.Split(lsOut, "\x00") {
				f = cleanRepoRelPath(f)
				if f != "" && strings.HasSuffix(strings.ToLower(f), ".nix") {
					untrackedNix[f] = true
				}
			}
		}
	}

	changed := ParseUnifiedDiffChangedLines(diffText)

	if len(diags) == 0 {
		return nil, nil
	}

	out := make([]Diagnostic, 0, len(diags))
	for _, d := range diags {
		rel := canonicalizeToRepoRel(d.File, topLevel, absRepoDir)
		if rel == "" {
			continue
		}
		if untrackedNix[rel] {
			out = append(out, d)
			continue
		}
		ranges := changed[rel]
		if len(ranges) == 0 {
			continue
		}
		startLine := d.Line
		endLine := d.EndLine
		if endLine < startLine {
			endLine = startLine
		}
		if intersectsAnyRange(startLine, endLine, ranges) {
			out = append(out, d)
		}
	}
	return out, nil
}

func intersectsAnyRange(start, end int, ranges []LineRange) bool {
	for _, r := range ranges {
		if start <= r.End && end >= r.Start {
			return true
		}
	}
	return false
}

func canonicalizeToRepoRel(filePath, topLevel, absRepoDir string) string {
	if filePath == "" || strings.HasPrefix(filePath, "<") {
		return ""
	}
	tryAbs := func(abs string) (string, bool) {
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		rel, err := filepath.Rel(topLevel, abs)
		if err != nil || strings.HasPrefix(rel, "..") {
			return "", false
		}
		return cleanRepoRelPath(rel), true
	}

	if filepath.IsAbs(filePath) {
		if rel, ok := tryAbs(filePath); ok {
			return rel
		}
		return cleanRepoRelPath(filePath)
	}

	// Relative path: try relative to repoDir first, then topLevel, then cwd.
	if absRepoDir != "" {
		if rel, ok := tryAbs(filepath.Join(absRepoDir, filePath)); ok {
			return rel
		}
	}
	if rel, ok := tryAbs(filepath.Join(topLevel, filePath)); ok {
		return rel
	}
	if abs, err := filepath.Abs(filePath); err == nil {
		if rel, ok := tryAbs(abs); ok {
			return rel
		}
	}
	return cleanRepoRelPath(filePath)
}

func gitTopLevel(repoDir string) (string, error) {
	out, err := runGit(repoDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository (%s): %w", repoDir, err)
	}
	top := strings.TrimSpace(out)
	if resolved, err := filepath.EvalSymlinks(top); err == nil {
		top = resolved
	}
	return top, nil
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("%w: %s", err, errMsg)
		}
		return "", err
	}
	return stdout.String(), nil
}
