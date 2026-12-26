package lint

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF089: Heavy `runCommand` builder used only to write a static file or symlink.
func (a *analyzer) checkHeavyBuilderForStaticFile(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if len(args) != 3 {
		return
	}
	se, ok := nixparse.UnwrapParen(args[2]).(*nixparse.StringExpr)
	if !ok {
		return
	}
	raw := extractStringLiteralText(se)
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "\n") {
		// Allow single-command scripts or simple `cat <<EOF > $out ... EOF` heredocs.
		if !isSimpleHeredocToOut(trimmed) {
			return
		}
		a.emit("PERF089", app.Span,
			fmt.Sprintf("`%s` spawns a full `stdenv` builder sandbox just to write a static file via heredoc.", fnName),
			"Use `pkgs.writeText` / `pkgs.writeTextFile` (or `builtins.toFile`) to avoid unnecessary builder sandbox overhead.",
			nil)
		return
	}
	// Single-line script checks (no pipes or subshells doing real build work).
	if strings.ContainsAny(trimmed, "|&;`") || strings.Contains(trimmed, "$(") {
		return
	}
	if (strings.HasPrefix(trimmed, "echo ") || strings.HasPrefix(trimmed, "printf ")) && strings.HasSuffix(trimmed, "> $out") {
		a.emit("PERF089", app.Span,
			fmt.Sprintf("`%s` spawns a full `stdenv` builder sandbox just to write text to `$out`.", fnName),
			"Use `pkgs.writeText` (or `builtins.toFile` when there are no store-path references) for faster, lighter builds.",
			nil)
		return
	}
	if strings.HasPrefix(trimmed, "ln -s ") && strings.HasSuffix(trimmed, " $out") {
		a.emit("PERF089", app.Span,
			fmt.Sprintf("`%s` spawns a full `stdenv` builder sandbox just to create a single symlink.", fnName),
			"Consider `pkgs.linkFarm` or `pkgs.runCommandNoCC` for minimal build-time overhead.",
			nil)
	}
}

func extractStringLiteralText(se *nixparse.StringExpr) string {
	var b strings.Builder
	for _, p := range se.Parts {
		if p.IsExpr {
			b.WriteString("${...}")
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func isSimpleHeredocToOut(s string) bool {
	lines := strings.Split(s, "\n")
	if len(lines) < 3 {
		return false
	}
	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, "cat <<") || !strings.HasSuffix(first, "> $out") {
		return false
	}
	// Must only have the heredoc ending at the last line (no extra commands after EOF).
	last := strings.TrimSpace(lines[len(lines)-1])
	return last == "EOF" || last == "END" || last == "'EOF'" || last == `"EOF"`
}

// PERF090: `stdenv.mkDerivation` with `dontUnpack = true;` (or `src = null;`) and `installPhase`
// missing `dontConfigure`/`dontBuild` (or using full `stdenv` instead of `stdenvNoCC`).
func (a *analyzer) checkMkDerivationBuildPerf(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	as := extractMkDerivationAttrSet(arg)
	if as == nil {
		return
	}

	var (
		hasDontUnpack       bool
		hasSrcNull          bool
		hasInstallPhase     bool
		hasBuildPhase       bool
		hasConfigurePhase   bool
		hasDontBuild        bool
		hasPhases           bool
		hasParallelBuilding bool
		buildPhaseBinding   *nixparse.AttrBinding
	)

	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		key := ab.Path[0].Static
		switch key {
		case "dontUnpack":
			if isIdentNamed(ab.Value, "true") {
				hasDontUnpack = true
			}
		case "src":
			if isIdentNamed(ab.Value, "null") {
				hasSrcNull = true
			}
		case "installPhase":
			hasInstallPhase = true
		case "buildPhase":
			hasBuildPhase = true
			buildPhaseBinding = ab
		case "configurePhase":
			hasConfigurePhase = true
		case "dontBuild":
			if isIdentNamed(ab.Value, "true") {
				hasDontBuild = true
			}
		case "phases":
			hasPhases = true
		case "enableParallelBuilding":
			if isIdentNamed(ab.Value, "true") {
				hasParallelBuilding = true
			}
		}
	}

	// PERF090: stdenv.mkDerivation with dontUnpack/src=null and installPhase only, missing dontBuild.
	// Skip derivations that already set dontBuild = true, use stdenvNoCC, or use non-stdenv language builders.
	isNoCC := strings.Contains(fnName, "NoCC")
	if !isNoCC && shortFnName(fnName) == "mkDerivation" &&
		(hasDontUnpack || hasSrcNull) && hasInstallPhase && !hasBuildPhase && !hasConfigurePhase && !hasPhases && !hasDontBuild {
		extra := ""
		if strings.Contains(fnName, "stdenv.") {
			extra = " and consider `stdenvNoCC.mkDerivation` if no C compiler is needed"
		}
		a.emit("PERF090", app.Span,
			fmt.Sprintf("`%s` sets `dontUnpack`/`src = null` with `installPhase` but does not disable `configurePhase`/`buildPhase`.", fnName),
			fmt.Sprintf("Add `dontConfigure = true; dontBuild = true;`%s to skip unnecessary build phases.", extra),
			nil)
	}

	// PERF091: custom `buildPhase` invoking `make` without `-j` or `$NIX_BUILD_CORES`.
	if buildPhaseBinding != nil && !hasParallelBuilding {
		if se, ok := nixparse.UnwrapParen(buildPhaseBinding.Value).(*nixparse.StringExpr); ok {
			txt := extractStringLiteralText(se)
			if hasSingleCoreMakeCommand(txt) {
				a.emit("PERF091", buildPhaseBinding.Span,
					"Custom `buildPhase` invokes `make` without `-j$NIX_BUILD_CORES`, forcing a single-core build.",
					"Pass `-j$NIX_BUILD_CORES` (e.g. `make -j$NIX_BUILD_CORES`) or set `enableParallelBuilding = true;` and use the default `buildPhase`.",
					nil)
			}
		}
	}
}

func extractMkDerivationAttrSet(arg nixparse.Expr) *nixparse.AttrSetExpr {
	u := nixparse.UnwrapParen(arg)
	if as, ok := u.(*nixparse.AttrSetExpr); ok {
		return as
	}
	// Support `stdenv.mkDerivation (finalAttrs: { ... })`
	if lam, ok := u.(*nixparse.LambdaExpr); ok && !lam.HasFormals {
		if as, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.AttrSetExpr); ok {
			return as
		}
	}
	return nil
}

var reMakeInvocation = regexp.MustCompile(`(?m)(?:^|[;&|]\s*)make(?:\s+([^\n;&|]*))?$`)

func hasSingleCoreMakeCommand(script string) bool {
	if strings.Contains(script, "NIX_BUILD_CORES") || strings.Contains(script, "MAKEFLAGS") {
		return false
	}
	matches := reMakeInvocation.FindAllStringSubmatch(script, -1)
	for _, m := range matches {
		args := ""
		if len(m) > 1 {
			args = m[1]
		}
		if strings.Contains(args, "-j") || strings.Contains(args, "--jobs") {
			continue
		}
		// Skip trivial non-compile targets like `make clean` or `make install`.
		trimArgs := strings.TrimSpace(args)
		if trimArgs == "clean" || trimArgs == "install" || strings.HasPrefix(trimArgs, "install ") {
			continue
		}
		return true
	}
	return false
}

// PERF092: `dockerTools.buildImage` creates a single monolithic layer instead of `buildLayeredImage`.
func (a *analyzer) checkDockerMonolithicBuildImage(app *nixparse.AppExpr, fnName string) {
	if fnName != "dockerTools.buildImage" && !strings.HasSuffix(fnName, ".dockerTools.buildImage") {
		return
	}
	a.emit("PERF092", app.Span,
		"`dockerTools.buildImage` packs all store paths into a single monolithic image layer, busting Docker cache on any change.",
		"Prefer `dockerTools.buildLayeredImage` so unchanged dependency layers are cached and reused across rebuilds and pushes.",
		nil)
}

// PERF093: `fetchFromGitHub`/`fetchFromGitLab`/`fetchgit`/`builtins.fetchGit` with `leaveDotGit = true`
// (excluding calls that clean `.git` in `postFetch`). `fetchSubmodules = true` is NOT flagged by default
// because upstream repositories typically require their submodules.
func (a *analyzer) checkFetchSubmodulesOrDotGit(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	short := shortFnName(fnName)
	switch short {
	case "fetchFromGitHub", "fetchFromGitLab", "fetchgit", "fetchGit":
	default:
		return
	}
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok {
		return
	}
	var leaveDotGitBinding *nixparse.AttrBinding
	cleansDotGit := false
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		switch ab.Path[0].Static {
		case "leaveDotGit":
			if isIdentNamed(ab.Value, "true") {
				leaveDotGitBinding = ab
			}
		case "postFetch":
			postSrc := a.file.Slice(ab.Value.GetSpan())
			if strings.Contains(postSrc, ".git") && strings.Contains(postSrc, "rm") {
				cleansDotGit = true
			}
		}
	}
	if leaveDotGitBinding != nil && !cleansDotGit {
		a.emit("PERF093", leaveDotGitBinding.Span,
			fmt.Sprintf("`%s` with `leaveDotGit = true` copies the entire `.git` object database into `/nix/store` and is fragile across git versions.", short),
			"Remove `leaveDotGit = true` unless the build strictly inspects git history; prefer passing version metadata explicitly.",
			nil)
	}
}
