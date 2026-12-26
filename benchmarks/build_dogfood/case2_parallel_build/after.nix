{ stdenv, lib }:

stdenv.mkDerivation {
  pname = "bld005-parallel-bench";
  version = "1.0.0";
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./Makefile
      ./src
    ];
  };
  makeFlags = [ "CC=${stdenv.cc.targetPrefix}cc" ];

  installPhase = ''
    runHook preInstall
    mkdir -p $out/bin
    install -m755 parallel-bench $out/bin/parallel-bench
    runHook postInstall
  '';
  enableParallelBuilding = true;
}
