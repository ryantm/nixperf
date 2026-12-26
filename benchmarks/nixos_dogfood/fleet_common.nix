# Shared base definitions for Benchmark 1: Multi-Host NixOS Fleet (Shared pkgs vs Per-Host Overlays).
# Uses real nixpkgs/nixos/lib/eval-config.nix with realistic services & overlays.
{ nixpkgs ? <nixpkgs> }:
let
  evalConfig = import (nixpkgs + "/nixos/lib/eval-config.nix");
  system = "x86_64-linux";

  # Two realistic overlays (similar to nixfiles' modules/common.nix & systems/nixarchy-desktop.nix)
  overlay1 = _final: prev: {
    # Realistic lightweight package overrides that force overlay fixpoint composition
    dogfoodGreeting = prev.writeText "dogfood-greeting" "hello from overlay1";
  };
  overlay2 = final: prev: {
    dogfoodBanner = prev.writeText "dogfood-banner" "banner using ${final.dogfoodGreeting}";
  };
  overlays = [ overlay1 overlay2 ];
  nixpkgsConfig = { };

  # Common base NixOS module shared by all 4 hosts
  baseModule = { config, pkgs, lib, ... }: {
    fileSystems."/" = {
      device = "/dev/sda1";
      fsType = "ext4";
    };
    boot.loader.grub.device = "/dev/sda";
    documentation.doc.enable = false;
    documentation.info.enable = false;
    documentation.nixos.enable = false;
    services.openssh = {
      enable = true;
      settings.PermitRootLogin = "no";
      settings.PasswordAuthentication = false;
    };
    networking.firewall = {
      enable = true;
      allowedTCPPorts = [ 22 ];
    };
    environment.etc."dogfood-banner".source = pkgs.dogfoodBanner;
    users.users.ops = {
      isSystemUser = true;
      group = "ops";
    };
    users.groups.ops = { };
    system.stateVersion = "25.05";
  };

  # Four realistic server roles in a NixOS fleet
  hostModules = {
    web = { ... }: {
      networking.hostName = "web01";
      networking.firewall.allowedTCPPorts = [ 80 443 ];
      services.nginx = {
        enable = true;
        recommendedGzipSettings = true;
        recommendedOptimisation = true;
        virtualHosts."app.example.com" = {
          locations."/".return = "200 'ok'";
        };
      };
    };
    db = { ... }: {
      networking.hostName = "db01";
      services.postgresql = {
        enable = true;
        ensureDatabases = [ "app" "analytics" ];
      };
    };
    proxy = { ... }: {
      networking.hostName = "proxy01";
      networking.firewall.allowedTCPPorts = [ 80 443 ];
      services.nginx = {
        enable = true;
        virtualHosts."edge.example.com" = {
          locations."/api".proxyPass = "http://127.0.0.1:8080";
        };
      };
    };
    worker = { pkgs, ... }: {
      networking.hostName = "worker01";
      systemd.services.job-runner = {
        description = "Background job worker";
        wantedBy = [ "multi-user.target" ];
        serviceConfig = {
          Type = "simple";
          User = "ops";
          ExecStart = "${pkgs.coreutils}/bin/sleep infinity";
        };
      };
    };
  };
in
{
  inherit evalConfig system overlays nixpkgsConfig baseModule hostModules;
}
