# PERF092 — `dockerTools.buildImage` packs everything into one monolithic layer instead of `buildLayeredImage` {#perf092}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF092` (`docker-monolithic-build-image`) |
| **Severity** | `info` |
| **Category** | `build` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF092]` |

## Why it hurts

`pkgs.dockerTools.buildImage` copies the entire runtime closure (libc, language runtimes, shared libraries, and application code) into a single tarball layer. Whenever a single byte of application code changes, Nix must rebuild the entire tarball from scratch, and container registries and hosts must upload, download, and unpack the full multi-hundred-megabyte layer with zero cache reuse.

`pkgs.dockerTools.buildLayeredImage` partitions store paths by popularity/closure rank into separate OCI/Docker layers (up to `maxLayers`, default 100), so stable base dependencies stay cached across builds, pushes, and deployments. Note that `buildLayeredImage` emits slightly more derivation metadata during Nix evaluation in both C++ Nix and `iets`, which is vastly outweighed by build and registry-transfer savings.

## Before (slow)

```nix
pkgs.dockerTools.buildImage {
  name = "my-service";
  tag = "latest";
  copyToRoot = pkgs.buildEnv {
    name = "image-root";
    paths = [ myService pkgs.cacert ];
  };
}
```

## After (fast)

```nix
pkgs.dockerTools.buildLayeredImage {
  name = "my-service";
  tag = "latest";
  contents = [ myService pkgs.cacert ];
}
```

## When to ignore / Edge cases

- **`runAsRoot` and `fromImage` workflows**: `buildImage` supports `runAsRoot` inside a VM to mutate the root filesystem (creating `/etc/passwd`, running init scripts, etc.), whereas `buildLayeredImage` builds pure store-path layers (use `extraCommands` or `fakeRootCommands` instead). Integration tests specifically testing `buildImage` layer unpacking should stay on `buildImage`.
- **Single-binary static containers**: Tiny scratch images containing only one static binary gain nothing from multi-layering.
- Suppress intentional uses with `# nixperf: ignore[PERF092]`.

## See also

[PERF089](#perf089), [PERF090](#perf090), [RT021](#rt021)
