{ pkgs, config, ... }:

# The orrery Go dev shell. devenv.nix imports this module.

let
  # Connect-Kotlin's generator, pinned to its Maven Central jar. The jar is self-contained, and the wrapper runs it
  # on a pinned headless JDK so the generator never picks up the caller's Java.
  protocGenConnectKotlinJar = pkgs.fetchurl {
    url = "https://repo1.maven.org/maven2/com/connectrpc/protoc-gen-connect-kotlin/0.10.0/protoc-gen-connect-kotlin-0.10.0.jar";
    hash = "sha256-MNFmuoe2yaTfpQGiJB8jsMZSOWCCinmLzkUpSYjMxls=";
  };
  protoc-gen-connect-kotlin = pkgs.writeShellScriptBin "protoc-gen-connect-kotlin" ''
    exec ${pkgs.jdk17_headless}/bin/java -jar ${protocGenConnectKotlinJar} "$@"
  '';
  webNodeModules = (import ./nix/web-node-modules.nix) pkgs;
  linkNodeModules = "${pkgs.path}/pkgs/build-support/node/import-npm-lock/hooks/link-node-modules.js";
in

{
  packages = [
    pkgs.buf
    pkgs.delve
    pkgs.esbuild
    pkgs.git
    pkgs.go_1_27
    pkgs.golangci-lint
    pkgs.goose
    pkgs.gopls
    # inotifywait: scripts/gate-remote-test.sh waits on file events, never on a clock.
    pkgs.inotify-tools
    pkgs.jq
    pkgs.just
    pkgs.nodejs
    pkgs.procps
    pkgs.prometheus.cli
    pkgs.protobuf
    pkgs.protoc-gen-connect-go
    pkgs.protoc-gen-es
    pkgs.protoc-gen-go
    pkgs.ripgrep
    pkgs.rsync
    pkgs.sqlc
    pkgs.tmux
    pkgs.typescript
    pkgs.util-linux
    protoc-gen-connect-kotlin
  ];

  # Go's module and build caches are shared across worktrees under a common
  # path, so a new worktree does not redownload modules or rebuild the cache.
  env.GOMODCACHE = "${builtins.getEnv "HOME"}/.cache/orrery/mod";
  env.GOCACHE = "${builtins.getEnv "HOME"}/.cache/orrery/build";

  # The store's SQLite driver, mattn/go-sqlite3, builds its pre-update hook, which records the epics each write moves,
  # only under sqlite_preupdate_hook; without it the hook is a no-op, and internal/store refuses to compile (see
  # internal/store/needs_preupdate_hook.go). libsqlite3 links nixpkgs' SQLite, which is built with the pre-update hook,
  # in place of compiling the SQLite amalgamation the driver bundles, a single C file a cold build spends about 40 CPU
  # seconds on. cgo finds its header and library through CGO_CFLAGS and CGO_LDFLAGS, and the rpath lets the test
  # binaries and the binaries the tests build load it. Every go build, test and lint in the shell takes the tags from
  # GOFLAGS.
  #
  # -trimpath keeps the checkout's directory out of what Go compiles, and so out of the build cache's keys. Without it
  # each worktree's packages are cached under that worktree's path, and every new worktree (a task's, an evidence
  # capture's, a node check's) compiles the whole module again, however warm the shared cache is. With it, worktrees at
  # the same source share each compiled package.
  #
  # The exception is the lint: scripts/lint.sh runs golangci-lint with GOFLAGS minus -trimpath. golangci-lint reads
  # a cgo package's cgo-generated files through the shared cache, and under -trimpath those carry //line paths to the
  # directory of whichever checkout compiled the package first. Once that checkout is removed, a lint in another one
  # fails with "parse input file". Without -trimpath the cache keys hold the directory, so each checkout's lint reads
  # its own files. Tests and builds keep -trimpath.
  env.GOFLAGS = "-trimpath -tags=sqlite_preupdate_hook,libsqlite3";
  env.CGO_CFLAGS = "-O2 -g -I${pkgs.sqlite.dev}/include";
  env.CGO_LDFLAGS = "-L${pkgs.sqlite.out}/lib -Wl,-rpath,${pkgs.sqlite.out}/lib";

  # golangci-lint's cache keys analysis results by package import path, which
  # is identical across worktrees. A shared cache would replay one worktree's
  # results and file paths inside another, so keep it per checkout.
  env.GOLANGCI_LINT_CACHE = "${config.devenv.root}/.golangci-cache";

  # `nix develop` exported SHELL as bash. Tests that attach tmux clients through
  # script(1) run their command with $SHELL, so keep it bash rather than the
  # caller's login shell. devenv drops SHELL from env.*, so export it here.
  #
  # web/node_modules is a directory of symlinks into webNodeModules, linked the way importNpmLock's
  # linkNodeModulesHook links it. Entering the shell rebuilds the links, so a changed lockfile is picked up.
  enterShell = ''
    mkdir -p "$GOMODCACHE" "$GOCACHE" "$GOLANGCI_LINT_CACHE"
    export SHELL=${pkgs.bashInteractive}/bin/bash
    (cd "${config.devenv.root}/web" && ${pkgs.nodejs}/bin/node ${linkNodeModules} ${builtins.storeDir} ${webNodeModules}/node_modules)
  '';
}
