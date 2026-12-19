{ pkgs, config, ... }:

# The orrery Go dev shell. devenv.nix imports this module.

let
  # Bubblewrap receives this closure only. Do not expose the developer shell,
  # the entire Nix store or the caller's PATH to a private journey.
  journeyTools = pkgs.buildEnv {
    name = "orrery-journey-tools";
    paths = with pkgs; [
      bash coreutils findutils git gnugrep gnused gawk tmux postgresql_18
      util-linux procps go_1_27
    ];
    # initdb and postgres resolve data and loadable modules relative to bin.
    pathsToLink = [ "/bin" "/share/postgresql" "/share/git-core" "/libexec/git-core" ];
    postBuild = ''
      ln -s ${pkgs.postgresql_18}/lib "$out/lib"
      # Private Git tag signing uses a disposable key created inside the sandbox.
      ln -s ${pkgs.openssh}/bin/ssh-keygen "$out/bin/ssh-keygen"
    '';
  };
  journeyClosure = pkgs.closureInfo {
    rootPaths = [ journeyTools pkgs.sqlite pkgs.stdenv.cc.cc.lib ];
  };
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
  env.ORRERY_JOURNEY_TOOLS = pkgs.lib.optionalString pkgs.stdenv.hostPlatform.isLinux "${journeyTools}";
  env.ORRERY_JOURNEY_CLOSURE = pkgs.lib.optionalString pkgs.stdenv.hostPlatform.isLinux "${journeyClosure}/store-paths";

  packages = pkgs.lib.optional pkgs.stdenv.hostPlatform.isLinux pkgs.bubblewrap ++ [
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
    pkgs.nixd
    # The store migration tests create private, socket-only PostgreSQL clusters.
    pkgs.postgresql_18
    pkgs.procps
    pkgs.prometheus.cli
    pkgs.protobuf
    pkgs.protoc-gen-connect-go
    pkgs.protoc-gen-es
    pkgs.protoc-gen-go
    # scripts/role-parity.sh reads the registry and the store with tomllib and sqlite3.
    (pkgs.python3.withPackages (ps: [ps.psycopg]))
    pkgs.pyright
    pkgs.ripgrep
    pkgs.rsync
    pkgs.sqlc
    pkgs.tmux
    pkgs.typescript
    pkgs.typescript-language-server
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
  # the same source share each compiled package. A cgo package is the exception that names its directory: cgo writes
  # the source path into its generated files, so the package keys its output by it with a `#cgo CFLAGS: -I${SRCDIR}`
  # line of its own (internal/store/sqlitestats.go). CONTRIBUTING.md has the reason. scripts/lint.sh drops -trimpath
  # for golangci-lint alone: lint reads a cgo package's source through this cache, whose //line directives name the
  # checkout that built it.
  env.ORRERY_MERMAID = import ./mermaid.nix pkgs;
  env.GOFLAGS = "-trimpath -tags=sqlite_preupdate_hook,libsqlite3";
  env.CGO_CFLAGS = "-O2 -g -I${pkgs.sqlite.dev}/include";
  env.CGO_LDFLAGS = "-L${pkgs.sqlite.out}/lib -Wl,-rpath,${pkgs.sqlite.out}/lib";

  # golangci-lint's cache is shared by every checkout on the machine, beside Go's caches, because it keys each package's
  # results by the package's content, not by its checkout path. A second checkout reuses a package's results only where
  # its source and dependencies match, and a change in any checkout is still analysed and reported. Measured with
  # golangci-lint v2.15.0: a second copy linted with the first copy's cache took 7 CPU s against 571 cold, and still
  # reported an unused function added in the second copy. A cgo package names its directory (its `#cgo CFLAGS:
  # -I${SRCDIR}` line), so it is analysed again in each checkout. CONTRIBUTING.md has the reason.
  env.GOLANGCI_LINT_CACHE = "${builtins.getEnv "HOME"}/.cache/orrery/golangci-lint";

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
