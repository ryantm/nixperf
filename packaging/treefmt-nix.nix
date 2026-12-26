# treefmt-nix integration snippet for nixperf
#
# Import or merge this into your treefmt-nix configuration (e.g. inside
# `treefmt-nix.lib.evalModule pkgs { ... }` or flake-parts `perSystem.treefmt`).
# Requires `nixperf` in `pkgs` (for example via the `github:ryantm/nixperf` flake input).
{ pkgs, ... }:
{
  projectRootFile = "flake.nix";

  # Run nixfmt alongside nixperf's deterministic safe auto-fixer.
  programs.nixfmt.enable = true;

  settings.formatter.nixperf = {
    command = pkgs.lib.getExe pkgs.nixperf;
    options = [
      "lint"
      "-fix"
      "-fail-on"
      "none"
    ];
    includes = [ "*.nix" ];
    # Run nixperf auto-fixes before nixfmt formats the resulting code.
    priority = -1;
  };
}
