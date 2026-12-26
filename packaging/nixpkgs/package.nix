{
  lib,
  buildGoModule,
  fetchFromGitHub,
  versionCheckHook,
  nix-update-script,
}:

buildGoModule (finalAttrs: {
  pname = "nixperf";
  version = "0.1.0";

  src = fetchFromGitHub {
    owner = "ryantm";
    repo = "nixperf";
    tag = "v${finalAttrs.version}";
    hash = lib.fakeHash;
  };

  vendorHash = null;

  subPackages = [ "cmd/nixperf" ];

  ldflags = [
    "-s"
    "-w"
  ];

  # Live `nix eval` integration tests require access to the Nix daemon,
  # which is unavailable inside the Nix build sandbox.
  checkFlags = [
    "-skip=TestLiveProfile|TestOptimizeCorrelates|TestDeterministicAutoFixesPreserveNixSemantics|TestParseRealWorldCorpus|TestParallelLintSpeedRealCorpus"
  ];

  nativeInstallCheckInputs = [ versionCheckHook ];
  versionCheckProgramArg = "version";
  doInstallCheck = true;

  passthru.updateScript = nix-update-script { };

  meta = {
    description = "Nix evaluation profiler, LLM-digestible trace generator, and fast pathological-pattern linter";
    homepage = "https://github.com/ryantm/nixperf";
    changelog = "https://github.com/ryantm/nixperf/releases/tag/v${finalAttrs.version}";
    license = lib.licenses.cc0;
    maintainers = with lib.maintainers; [ ryantm ];
    mainProgram = "nixperf";
  };
})
