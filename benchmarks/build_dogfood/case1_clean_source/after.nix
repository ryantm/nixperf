{ stdenv, lib }:

stdenv.mkDerivation {
  pname = "bld001-hashcheck";
  version = "1.0.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./Makefile
      ./src
    ];
  };
  makeFlags = [ "CC=${stdenv.cc.targetPrefix}cc" ];
  enableParallelBuilding = true;

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    install -m755 hashcheck $out/bin/hashcheck
    runHook postInstall
  '';
}
