package report

import (
	"path"
	"path/filepath"
	"strings"
)

// CleanRelPath normalizes a repository-relative path to forward slashes,
// strips leading "./" and "/", and returns "" for empty or "." paths.
func CleanRelPath(p string) string {
	s := filepath.ToSlash(strings.TrimSpace(p))
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.TrimPrefix(s, "/")
	if s == "" || s == "." {
		return ""
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// NormalizeFilePath canonicalizes a Nix source file path for display:
// empty or "«string»..." paths become "<expr>", other "«...»" internal locations
// are preserved, "/nix/store/<32-char-hash>-<name>/sub/path" becomes "<name>/sub/path",
// and other paths are cleaned with filepath.Clean.
func NormalizeFilePath(p string) string {
	if p == "" || strings.HasPrefix(p, "«string»") {
		return "<expr>"
	}
	if strings.HasPrefix(p, "«") {
		return p
	}
	if strings.HasPrefix(p, "/nix/store/") {
		rest := p[len("/nix/store/"):]
		slash := strings.IndexByte(rest, '/')
		if slash > 33 && rest[32] == '-' {
			drvName := rest[33:slash]
			subPath := rest[slash+1:]
			return "<" + drvName + ">/" + subPath
		}
		return p
	}
	return filepath.Clean(p)
}

// NormalizeFilePathWithScope normalizes a Nix source file path and classifies its
// scope as "expr", "internal", "store", or "user". User paths inside workDir are
// made relative to workDir.
func NormalizeFilePathWithScope(p, workDir string) (norm string, scope string) {
	if p == "" || strings.HasPrefix(p, "«string»") {
		return "<expr>", "expr"
	}
	if strings.HasPrefix(p, "«") {
		return p, "internal"
	}
	if strings.HasPrefix(p, "/nix/store/") {
		return NormalizeFilePath(p), "store"
	}
	if workDir != "" {
		if rel, err := filepath.Rel(workDir, p); err == nil && !strings.HasPrefix(rel, "..") {
			return rel, "user"
		}
	}
	return p, "user"
}
