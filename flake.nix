{
  description = "nixperf — Nix evaluation profiler, LLM trace generator, and fast pathological-pattern linter";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: rec {
        nixperf = pkgs.buildGoModule {
          pname = "nixperf";
          version = "0.1.0";
          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [
              ./go.mod
              ./cmd
              ./internal
              ./testdata
            ];
          };
          vendorHash = null;
          subPackages = [ "cmd/nixperf" ];

          # Live `nix eval` integration tests require access to the nix daemon,
          # so run unit tests that don't invoke an external nix daemon during sandboxed build.
          checkFlags = [ "-skip=TestLiveProfile|TestOptimizeCorrelates|TestDeterministicAutoFixesPreserveNixSemantics|TestParseRealWorldCorpus|TestParallelLintSpeedRealCorpus" ];

          meta = with pkgs.lib; {
            description = "Nix evaluation profiler, LLM-digestible trace generator, and ultra-fast pathological pattern linter";
            license = licenses.cc0;
            mainProgram = "nixperf";
          };
        };
        default = nixperf;
      });

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.nixperf}/bin/nixperf";
        };
      });

      checks = forAllSystems (pkgs: {
        nixperf-build = self.packages.${pkgs.stdenv.hostPlatform.system}.nixperf;
        nixperf-self-lint = pkgs.runCommand "nixperf-self-lint" { } ''
          ${self.packages.${pkgs.stdenv.hostPlatform.system}.nixperf}/bin/nixperf lint --fail-on warning ${./flake.nix}
          touch $out
        '';
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [ pkgs.go pkgs.gopls pkgs.nix ];
        };
      });
    };
}
