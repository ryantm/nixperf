{ stdenv, stdenvNoCC, lib }:

stdenvNoCC.mkDerivation {
  pname = "bld006-asset-bundle";
  version = "1.0.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./bin
      ./share
    ];
  };

  dontConfigure = true;
  dontBuild = true;

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin $out/share/bld006-asset-bundle
    install -m755 bin/bundle-info.sh $out/bin/bundle-info
    install -m644 share/schema.json $out/share/bld006-asset-bundle/schema.json
    install -m644 share/policy.toml $out/share/bld006-asset-bundle/policy.toml
    runHook postInstall
  '';
}
