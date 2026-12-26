# PERF100 — `builtins.fetchGit` with a remote URL and no `shallow = true;` clones full Git history during evaluation {#perf100}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF100` (`non-shallow-fetchgit`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF100]` |

## Why it hurts

`builtins.fetchGit` runs synchronously inside the Nix evaluator—not inside a parallelizable build sandbox. When given a remote URL (`https://`, `http://`, `ssh://`, `git://`, or `git@`) without `shallow = true;`, Nix fetches the repository's **entire Git commit history** into its local Git cache before hashing and copying the checkout tree into `/nix/store`.

In both C++ Nix and `iets`, this blocks evaluation (and stalls parallel evaluator workers waiting on the thunk) for seconds to minutes, downloads hundreds of megabytes of packfiles, and bloats `~/.cache/nix/gitv3` when only a single tree revision is needed.

## Before (slow)

```nix
builtins.fetchGit {
  url = "https://github.com/org/repo.git";
  rev = "0123456789abcdef0123456789abcdef01234567";
}
```

## After (fast)

```nix
builtins.fetchGit {
  url = "https://github.com/org/repo.git";
  rev = "0123456789abcdef0123456789abcdef01234567";
  shallow = true;
}
```

## When to ignore / Edge cases

- **Commit metadata needed at evaluation time**: `shallow = true;` omits `revCount` from the returned attrset (only `outPath`, `rev`, `shortRev`, `lastModified`, `lastModifiedDate`, `narHash` remain). If your expression explicitly inspects `revCount` or runs `git describe` across ancestor tags, a full clone is required.
- **Unadvertised commits**: Some Git servers disallow shallow fetching an arbitrary commit SHA unless `ref` is also supplied or `uploadpack.allowReachableSHA1InWant` is enabled on the remote.
- **Flakes**: Prefer declaring remote Git repositories in `flake.nix` `inputs` (which lock `narHash` and avoid eval-time fetches on cached runs). Suppress intentional full clones with `# nixperf: ignore[PERF100]`.

## See also

[PERF077](#perf077), [PERF093](#perf093), [RT017](#rt017)
