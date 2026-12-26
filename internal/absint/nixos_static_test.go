package absint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNixOSUnconditionalEvalPositive(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "imports with readDir and map",
			src: `
{ config, lib, pkgs, ... }:
{
  imports = [ ./base.nix ] ++ (map (f: ./sub + "/${f}") (builtins.attrNames (builtins.readDir ./sub)));
  config = lib.mkIf config.services.foo.enable { };
}
`,
		},
		{
			name: "imports with dynamic map ++",
			src: `
{ config, lib, pkgs, ... }:
{
  imports = [ ./a.nix ] ++ (map (x: ./mods + "/${x}.nix") [ "x" "y" ]);
}
`,
		},
		{
			name: "imports referencing pkgs",
			src: `
{ config, lib, pkgs, ... }:
{
  imports = [ "${pkgs.myModules}/foo.nix" ];
}
`,
		},
		{
			name: "top-level module attrset update with optionalAttrs",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.enable = lib.mkEnableOption "demo";
} // lib.optionalAttrs cfg.enable {
  config.environment.systemPackages = [ pkgs.hello ];
}
`,
		},
		{
			name: "unguarded config with // optionalAttrs",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = {
    networking.firewall.enable = true;
  } // lib.optionalAttrs cfg.enable {
    environment.systemPackages = [ pkgs.hello ];
  };
}
`,
		},
		{
			name: "config directly assigned optionalAttrs",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = lib.optionalAttrs config.services.demo.enable {
    environment.systemPackages = [ pkgs.hello ];
  };
}
`,
		},
		{
			name: "dynamic attribute key on unguarded config",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.key = lib.mkOption { type = lib.types.str; default = "a"; };
  config = {
    ${config.services.demo.key} = true;
  };
}
`,
		},
		{
			name: "top-level builtins.seq forcing let binding",
			src: `
{ config, lib, pkgs, ... }:
let
  data = builtins.fromJSON (builtins.readFile ./data.json);
in
builtins.seq data {
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = lib.mkIf config.services.demo.enable {
    environment.etc."demo.txt".text = data.name;
  };
}
`,
		},
		{
			name: "options description forcing pkgs",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.enable = lib.mkOption {
    type = lib.types.bool;
    default = false;
    description = pkgs.hello.meta.description;
  };
  config = lib.mkIf config.services.demo.enable { };
}
`,
		},
		{
			name: "options default forcing readFile/fromJSON",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.settings = lib.mkOption {
    type = lib.types.attrs;
    default = builtins.fromJSON (builtins.readFile ./defaults.json);
  };
  config = lib.mkIf config.services.demo.enable { };
}
`,
		},
		{
			name: "unguarded readFile in config when module has enable option",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = {
    environment.etc."demo.conf".text = builtins.readFile ./demo.conf;
  };
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.src)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			f := findByKind(rep.Findings, KindNixOSUnconditionalEval)
			if f == nil {
				t.Fatalf("expected %q finding, got: %+v", KindNixOSUnconditionalEval, rep.Findings)
			}
		})
	}
}

func TestNixOSMkMergeLoopPositive(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "mkMerge over foldl' with ++",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.items = lib.mkOption { type = lib.types.listOf lib.types.str; default = []; };
  config = lib.mkMerge (builtins.foldl' (acc: x: acc ++ [ { environment.etc.${x}.text = x; } ]) [] cfg.items);
}
`,
		},
		{
			name: "foldl' iteratively calling mkMerge",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.items = lib.mkOption { type = lib.types.listOf lib.types.str; default = []; };
  config = builtins.foldl' (acc: x: lib.mkMerge [ acc { environment.etc.${x}.text = x; } ]) {} cfg.items;
}
`,
		},
		{
			name: "mkMerge over map producing nested mkMerge",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.items = lib.mkOption { type = lib.types.listOf lib.types.str; default = []; };
  config = lib.mkMerge (map (x: lib.mkMerge [
    { environment.etc."${x}-a".text = x; }
    { environment.etc."${x}-b".text = x; }
  ]) cfg.items);
}
`,
		},
		{
			name: "mkMerge over nested map producing mkIf",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.groups = lib.mkOption { type = lib.types.listOf (lib.types.listOf lib.types.str); default = []; };
  config = lib.mkMerge (builtins.concatMap (g: map (x: lib.mkIf (x != "") { environment.etc.${x}.text = x; }) g) cfg.groups);
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.src)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			f := findByKind(rep.Findings, KindNixOSMkMergeLoop)
			if f == nil {
				t.Fatalf("expected %q finding, got: %+v", KindNixOSMkMergeLoop, rep.Findings)
			}
			if f.BigO != "O(N^2)" {
				t.Fatalf("expected O(N^2), got %s", f.BigO)
			}
		})
	}
}

func TestNixOSSubmoduleFanoutPositive(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "nested inline attrsOf submodule inside attrsOf submodule",
			src: `
{ config, lib, pkgs, ... }:
{
  options.services.demo.vhosts = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule {
      options.locations = lib.mkOption {
        type = lib.types.attrsOf (lib.types.submodule {
          options.proxyPass = lib.mkOption { type = lib.types.str; };
        });
        default = {};
      };
    });
    default = {};
  };
  config = lib.mkIf (config.services.demo.vhosts != {}) {};
}
`,
		},
		{
			name: "nested listOf submodule via let alias inside attrsOf submodule",
			src: `
{ config, lib, pkgs, ... }:
let
  vhostOpts = {
    options.rules = lib.mkOption {
      type = lib.types.listOf (lib.types.submodule {
        options.pattern = lib.mkOption { type = lib.types.str; };
      });
      default = [];
    };
  };
in
{
  options.services.demo.vhosts = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule vhostOpts);
    default = {};
  };
  config = lib.mkIf (config.services.demo.vhosts != {}) {};
}
`,
		},
		{
			name: "attrsOf submodule combined with unguarded config mkMerge loop",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.demo;
in
{
  options.services.demo.instances = lib.mkOption {
    type = lib.types.attrsOf (lib.types.submodule {
      options.port = lib.mkOption { type = lib.types.port; default = 8080; };
    });
    default = {};
  };
  config = lib.mkMerge (lib.mapAttrsToList (name: inst: {
    systemd.services."demo-${name}".script = "run --port ${toString inst.port}";
  }) cfg.instances);
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.src)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			f := findByKind(rep.Findings, KindNixOSSubmoduleFanout)
			if f == nil {
				t.Fatalf("expected %q finding, got: %+v", KindNixOSSubmoduleFanout, rep.Findings)
			}
		})
	}
}

func TestNixOSIdiomaticModulesZeroFalsePositives(t *testing.T) {
	cleanModules := []struct {
		name string
		src  string
	}{
		{
			name: "lazy let bindings with readFile and pkgs only used inside mkIf",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.myApp;
  script = pkgs.writeText "run.sh" (builtins.readFile ./run.sh);
  parsed = builtins.fromJSON (builtins.readFile ./config.json);
  mapped = lib.mapAttrs (k: v: toString v) cfg.extraEnv;
  filtered = lib.filter (x: x != "") cfg.extraArgs;
  nums = lib.genList (i: i + 1) 10;
in
{
  options.services.myApp = {
    enable = lib.mkEnableOption "myApp";
    package = lib.mkPackageOption pkgs "hello" { };
    extraEnv = lib.mkOption { type = lib.types.attrsOf lib.types.str; default = {}; };
    extraArgs = lib.mkOption { type = lib.types.listOf lib.types.str; default = []; };
  };
  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    systemd.services.myApp = {
      environment = mapped;
      script = "${script} ${lib.concatStringsSep " " filtered} ${toString parsed.port} ${toString (builtins.length nums)}";
    };
  };
}
`,
		},
		{
			name: "mkMerge of mkIf blocks with lazy let bindings (fleet.nix style)",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.our.fleet;
  buildScript = pkgs.writeText "fleet-build.sh" (builtins.readFile ./build.sh);
in
{
  options.our.fleet = {
    enable = lib.mkEnableOption "fleet";
    server = lib.mkEnableOption "fleet server";
  };
  config = lib.mkMerge [
    (lib.mkIf cfg.enable {
      systemd.services.fleet.script = "${buildScript}";
    })
    (lib.mkIf cfg.server {
      services.nginx.enable = true;
    })
  ];
}
`,
		},
		{
			name: "dynamic keys under leaf option inside mkIf (network.nix style)",
			src: `
{ config, lib, pkgs, ... }:
{
  options.our.network.enable = lib.mkEnableOption "network";
  config = lib.mkIf config.our.network.enable {
    networking.hosts =
      let prefix = "192.168.50"; in
      {
        "${prefix}.11" = [ "home1" ];
        "${prefix}.12" = [ "home2" ];
      };
  };
}
`,
		},
		{
			name: "leaf option using // optionalAttrs (home/default.nix style)",
			src: `
{ config, lib, pkgs, ... }:
let
  isLinux = pkgs.stdenv.isLinux;
in
{
  imports = [ ./base.nix ./extra.nix ];
  home.sessionVariables = {
    TERM = "xterm-256color";
  } // lib.optionalAttrs isLinux {
    WAYLAND_DISPLAY = "wayland-1";
  };
}
`,
		},
		{
			name: "single-level attrsOf submodule with mkIf guard",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.pool;
in
{
  options.services.pool = {
    enable = lib.mkEnableOption "pool";
    workers = lib.mkOption {
      type = lib.types.attrsOf (lib.types.submodule {
        options.threads = lib.mkOption { type = lib.types.int; default = 4; };
      });
      default = {};
    };
  };
  config = lib.mkIf cfg.enable {
    systemd.services = lib.mapAttrs (name: w: {
      script = "worker --threads ${toString w.threads}";
    }) cfg.workers;
  };
}
`,
		},
		{
			name: "flat mkMerge over map without nested loops or nested mkMerge",
			src: `
{ config, lib, pkgs, ... }:
let
  cfg = config.services.simple;
in
{
  options.services.simple = {
    enable = lib.mkEnableOption "simple";
    names = lib.mkOption { type = lib.types.listOf lib.types.str; default = []; };
  };
  config = lib.mkIf cfg.enable (lib.mkMerge (map (n: {
    environment.etc."${n}.conf".text = n;
  }) cfg.names));
}
`,
		},
		{
			name: "mkChangedOptionModule lazy lambda callback and static deprecation imports",
			src: `
{ config, lib, pkgs, ... }:
let
  mkCfg = txt: pkgs.writeText "cfg" txt;
  oldAttrs = [ "a" "b" ];
in
{
  imports = [
    (lib.mkChangedOptionModule [ "services" "demo" "old" ] [ "services" "demo" "new" ] (
      c: mkCfg c.services.demo.old
    ))
  ] ++ (map (k: lib.mkRemovedOptionModule [ "services" "demo" k ] "removed") oldAttrs);
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = lib.mkIf config.services.demo.enable { };
}
`,
		},
	}

	for _, tc := range cleanModules {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.src)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			for _, f := range rep.Findings {
				if strings.HasPrefix(f.Kind, "nixos_") {
					t.Fatalf("false positive NixOS finding on clean module %q: %+v", tc.name, f)
				}
			}
		})
	}
}

func TestRealRepoNixfilesAndNixpkgsModules(t *testing.T) {
	t.Run("nixfiles", func(t *testing.T) {
		nixfilesDir := "/home/ryantm/p/nixfiles"
		if _, err := os.Stat(nixfilesDir); err != nil {
			t.Skipf("nixfiles not present at %s: %v", nixfilesDir, err)
		}
		start := time.Now()
		rep, err := AnalyzePaths([]string{nixfilesDir}, nil)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("AnalyzePaths(%s) failed: %v", nixfilesDir, err)
		}
		if rep.FilesScanned == 0 {
			t.Fatalf("expected >0 files scanned in nixfiles")
		}
		if rep.ParseErrors != 0 {
			t.Fatalf("expected 0 parse errors in nixfiles, got %d", rep.ParseErrors)
		}
		t.Logf("Scanned %d files in nixfiles in %s: %d total findings", rep.FilesScanned, elapsed, len(rep.Findings))
		for _, f := range rep.Findings {
			t.Logf("  %s:%d:%d [%s] %s (%s) chain=%v — %s",
				filepath.Base(f.File), f.Line, f.Col, f.Kind, f.FunctionName, f.BigO, f.CallChain, f.Explanation)
		}
		// Clean idiomatic NixOS modules in nixfiles/modules/ should have zero NixOS false positives.
		for _, f := range rep.Findings {
			if strings.Contains(f.File, "/modules/") && strings.HasPrefix(f.Kind, "nixos_") {
				t.Errorf("unexpected NixOS static false positive in %s:%d [%s]: %s", f.File, f.Line, f.Kind, f.Explanation)
			}
		}
	})

	t.Run("nixpkgs_web_servers_databases_and_networking", func(t *testing.T) {
		dirs := []string{
			"/home/ryantm/p/nixpkgs/nixos/modules/services/web-servers",
			"/home/ryantm/p/nixpkgs/nixos/modules/services/databases",
			"/home/ryantm/p/nixpkgs/nixos/modules/services/networking",
		}
		for _, d := range dirs {
			if _, err := os.Stat(d); err != nil {
				t.Skipf("nixpkgs modules dir not present at %s: %v", d, err)
			}
		}
		start := time.Now()
		rep, err := AnalyzePaths(dirs, nil)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("AnalyzePaths on nixpkgs modules failed: %v", err)
		}
		t.Logf("Scanned %d nixpkgs NixOS module files in %s: %d total findings", rep.FilesScanned, elapsed, len(rep.Findings))
		byKind := make(map[string]int)
		for _, f := range rep.Findings {
			byKind[f.Kind]++
			if strings.HasPrefix(f.Kind, "nixos_") || f.Kind == KindCrossFileSuperlinear {
				t.Logf("  %s:%d:%d [%s] %s (%s) chain=%v — %s",
					f.File, f.Line, f.Col, f.Kind, f.FunctionName, f.BigO, f.CallChain, f.Explanation)
			}
		}
		t.Logf("Finding counts by kind: %+v", byKind)
		// Sanity-check idiomatic modules have zero NixOS false positives.
		for _, f := range rep.Findings {
			base := filepath.Base(f.File)
			if (base == "agate.nix" || base == "darkhttpd.nix" || base == "fcgiwrap.nix" || base == "frr.nix" || base == "knot.nix") && strings.HasPrefix(f.Kind, "nixos_") {
				t.Errorf("false positive on clean nixpkgs module %s: %+v", base, f)
			}
		}
	})

	t.Run("nixpkgs_lib_interproc", func(t *testing.T) {
		libDir := "/home/ryantm/p/nixpkgs/lib"
		if _, err := os.Stat(libDir); err != nil {
			t.Skipf("nixpkgs/lib not present at %s: %v", libDir, err)
		}
		start := time.Now()
		rep, err := AnalyzeRepo([]string{libDir}, []string{"tests"})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("AnalyzeRepo(%s) failed: %v", libDir, err)
		}
		byKind := make(map[string]int)
		for _, f := range rep.Findings {
			byKind[f.Kind]++
		}
		t.Logf("Scanned %d files in nixpkgs/lib in %s: %d total findings (%+v)",
			rep.FilesScanned, elapsed, len(rep.Findings), byKind)
		for _, f := range rep.Findings {
			if f.Kind == KindCrossFileSuperlinear {
				t.Logf("  [cross_file] %s:%d %s (%s) chain=%v",
					filepath.Base(f.File), f.Line, f.FunctionName, f.BigO, f.CallChain)
			}
		}
	})
}
