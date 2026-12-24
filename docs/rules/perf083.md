# PERF083: Dynamic `imports` using `readDir` / `listFilesRecursive` forces eager traversal of all module files {#perf083}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF083` |
| **Slug** | `module-dynamic-imports` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF083]` |

## Overview

Computing a NixOS or Home Manager module's `imports = ...` list via `builtins.readDir`, `lib.filesystem.listFilesRecursive`, or `lib.filesystem.packagesFromDirectoryRecursive` dynamically scans the directory tree during module discovery.

## Why this is slow

Every discovered `.nix` file is parsed and merged into the module graph unconditionally — even when most modules are disabled — while directory listings add filesystem stat overhead and invalidate evaluation caches whenever unrelated files are added or renamed.

## Bad

```nix
{ lib, ... }: {
  imports = lib.filesystem.listFilesRecursive ./modules;
}
```

## Good

```nix
{ ... }: {
  imports = [
    ./modules/networking.nix
    ./modules/services.nix
  ];
}
```

## How to fix

List module imports explicitly so Nix only parses and merges the modules actually used by a configuration.

## Related

[PERF020](#perf020), [PERF044](#perf044), [PERF070](#perf070)
