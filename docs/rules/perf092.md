# PERF092: `dockerTools.buildImage` packs everything into one monolithic layer instead of `buildLayeredImage` {#perf092}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF092` |
| **Slug** | `docker-monolithic-build-image` |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF092]` |

## Overview

`pkgs.dockerTools.buildImage` creates a container image with all runtime store paths packed into a single monolithic tarball layer.

## Why this is slow

Changing a single byte of your application invalidates the entire image layer, forcing Docker/Podman/OCI registries to re-archive, re-upload, and re-download hundreds of megabytes of unchanged dependencies (`glibc`, runtimes, libraries) on every deployment.

## Bad

```nix
pkgs.dockerTools.buildImage {
  name = "myapp";
  tag = "latest";
  copyToRoot = [ myapp ];
}
```

## Good

```nix
pkgs.dockerTools.buildLayeredImage {
  name = "myapp";
  tag = "latest";
  contents = [ myapp ];
}
```

## How to fix

Switch to `pkgs.dockerTools.buildLayeredImage` (or `pkgs.dockerTools.streamLayeredImage`) so stable Nix store dependencies are placed in separate reusable OCI layers.

## Related

[PERF089](#perf089), [PERF090](#perf090)
