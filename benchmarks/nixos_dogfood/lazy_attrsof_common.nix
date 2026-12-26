# Shared base definitions for Benchmark 2: NixOS `types.attrsOf` vs `types.lazyAttrsOf` (PERF070 / RT021 / RT026).
# Full real NixOS `eval-config.nix` evaluation with a realistic shared fleet executable registry
# where each host only consumes 2 of 216 entries.
{ nixpkgs ? <nixpkgs> }:
let
  lib = import (nixpkgs + "/lib");
  evalConfig = import (nixpkgs + "/nixos/lib/eval-config.nix");
  system = "x86_64-linux";
  sharedPkgs = import nixpkgs {
    inherit system;
    config = { };
    overlays = [ ];
  };

  baseModule = { ... }: {
    fileSystems."/" = {
      device = "/dev/sda1";
      fsType = "ext4";
    };
    boot.loader.grub.device = "/dev/sda";
    documentation.doc.enable = false;
    documentation.info.enable = false;
    documentation.nixos.enable = false;
    services.openssh.enable = true;
    services.nginx.enable = true;
    services.postgresql.enable = true;
    networking.firewall.enable = true;
    networking.firewall.allowedTCPPorts = [ 22 80 443 ];
    system.stateVersion = "25.05";
  };

  mkCatalogModule = attrsType: { config, lib, pkgs, ... }: {
    options.fleet.commands = lib.mkOption {
      type = attrsType lib.types.str;
      default = { };
      description = "Fleet-wide resolved executable paths.";
    };
    config = {
      fleet.commands =
        (builtins.listToAttrs (
          builtins.genList (i: {
            name = "job-script-${toString i}";
            value = "${pkgs.writeShellScript "job-script-${toString i}" "exec ${pkgs.coreutils}/bin/echo job-${toString i}"}";
          }) 200
        ))
        // {
          git = "${pkgs.git}/bin/git";
          jq = "${pkgs.jq}/bin/jq";
          pandoc = "${pkgs.pandoc}/bin/pandoc";
          rustc = "${pkgs.rustc}/bin/rustc";
          go = "${pkgs.go}/bin/go";
          python3 = "${pkgs.python3}/bin/python3";
          nodejs = "${pkgs.nodejs}/bin/node";
          ffmpeg = "${pkgs.ffmpeg}/bin/ffmpeg";
          grafana = "${pkgs.grafana}/bin/grafana";
          prometheus = "${pkgs.prometheus}/bin/prometheus";
          clang = "${pkgs.clang}/bin/clang";
          cmake = "${pkgs.cmake}/bin/cmake";
          neovim = "${pkgs.neovim}/bin/nvim";
          haproxy = "${pkgs.haproxy}/bin/haproxy";
          redis = "${pkgs.redis}/bin/redis-server";
          caddy = "${pkgs.caddy}/bin/caddy";
        };

      # This host only references 2 entries from the 216-entry fleet registry.
      systemd.services.fleet-health = {
        description = "Fleet health check";
        wantedBy = [ "multi-user.target" ];
        serviceConfig = {
          Type = "oneshot";
          ExecStart = "${config.fleet.commands.job-script-0}";
        };
      };
      environment.etc."fleet-git-path".text = config.fleet.commands.git;
    };
  };
in
{
  inherit lib evalConfig system sharedPkgs baseModule mkCatalogModule;
}
