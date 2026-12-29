{
  description = "Vada coding agent workspace";

  # devenv.nix/devenv.yaml own the Go dev shell. This flake and devenv.yaml pin
  # the SAME literal nixpkgs rev, so both share one toolchain. Move both together.
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/02c087f3fe673c9e317f206a627cb6b910336dbe";
  inputs.home-manager = {
    url = "github:nix-community/home-manager";
    inputs.nixpkgs.follows = "nixpkgs";
  };

  outputs =
    {
      self,
      nixpkgs,
      home-manager,
    }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});

      # The Android SDK is unfree, so the shell needs its own pkgs set with the
      # licence accepted. The SDK comes without an emulator: the unit tests and
      # the debug APK need only the platform, build tools, and platform-tools.
      androidPkgs = import nixpkgs {
        system = "x86_64-linux";
        config = {
          allowUnfree = true;
          android_sdk.accept_license = true;
        };
      };
      androidComposition = androidPkgs.androidenv.composeAndroidPackages {
        cmdLineToolsVersion = "20.0";
        platformToolsVersion = "37.0.1";
        buildToolsVersions = [ "36.0.0" ];
        platformVersions = [ "37.0" ];
      };
      androidSdk = "${androidComposition.androidsdk}/libexec/android-sdk";
      androidAapt2 = "${androidSdk}/build-tools/36.0.0/aapt2";
    in
    {
      packages = forAllSystems (
        pkgs:
        let
          webNodeModules = (import ./nix/web-node-modules.nix) pkgs;
          # The web page is bundled before the Go build and replaces the committed stub in the build's own copy of
          # internal/webui/dist, so the binary embeds the built page. scripts/build-web.sh is the one bundle command.
          # nixpkgs' buildGoModule takes its toolchain from the `go` it was called with, so the per-call `go` alone
          # leaves the build on the default Go; the override makes the toolchain go_1_27 as well.
          package = (pkgs.buildGoModule.override { go = pkgs.go_1_27; }) {
            pname = "vada";
            meta.mainProgram = "vada";
            version = "0.0.0";
            # Fleet builds install this package. The package check below runs the suite in CI.
            doCheck = false;
            src = ./.;
            go = pkgs.go_1_27;
            vendorHash = "sha256-6+kywA8smj8kdxoz7kUHdLd+m9jc5ZAsqreC56yAMgw=";
            # Only the package builds the page. Vendoring runs without Mermaid or the web toolchain.
            overrideModAttrs = _: { preBuild = ""; };
            subPackages = [
              "cmd/vada"
              "cmd/vadad"
            ];
            # SQLite remains the independent local request ledger.
            tags = ["libsqlite3"];
            buildInputs = [ pkgs.sqlite ];
            nativeBuildInputs = [ pkgs.esbuild ];
            VADA_MERMAID = import ./mermaid.nix pkgs;
            preBuild = ''
              ln -s ${webNodeModules}/node_modules web/node_modules
              bash scripts/build-web.sh web/build/page
              cp -r web/build/page/. internal/webui/dist/
            '';
            # The build records the commit it was built from, one line with the full commit id, or an empty file for a
            # tree with no commit, such as a dirty one. vada node reports it (buildinfo.CommitFile).
            postInstall =
              let
                commit = if self ? rev then self.rev + "\n" else "";
              in
              ''
                mkdir -p "$out/share/vada" "$out/libexec/vada"
                ln -s ${pkgs.nodejs}/bin/node "$out/libexec/vada/node"
                ln -s ${pkgs.typescript_5}/lib/node_modules/typescript/lib/typescript.js "$out/libexec/vada/typescript.js"
                printf '%s' ${pkgs.lib.escapeShellArg commit} > "$out/share/vada/commit"
              '';
          };
          # The installed binaries and the test sandbox have separate writable
          # caches. Seed both from the same compiler and vendored dependencies.
          goCache = pkgs.runCommandCC "vada-go-dependencies" {
            nativeBuildInputs = [ pkgs.go_1_27 ];
            buildInputs = [ pkgs.sqlite ];
          } ''
            mkdir source
            cd source
            cp ${./go.mod} go.mod
            cp ${./go.sum} go.sum
            ln -s ${package.goModules} vendor
            export GOCACHE="$TMPDIR/go-cache" GOPATH="$TMPDIR/go"
            export GOFLAGS="-mod=vendor -trimpath -tags=libsqlite3 -p=$NIX_BUILD_CORES"
            # The vendor tree also contains dependencies for other platforms.
            go list -e -f '{{if not .Incomplete}}{{.ImportPath}}{{end}}' ./vendor/... > packages
            # The generated protocol and the standard packages used only by
            # Vada and its tests are absent from the vendor import graph.
            mkdir internal
            cp -r ${./internal/gen} internal/gen
            go build -o /dev/null $(cat packages) ./internal/gen/... go/types net/http/httputil net/http/httptest time/tzdata
            tar -cf "$out" -C "$GOCACHE" .
          '';
        in
        {
          vada = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
          default = package.overrideAttrs (old: {
            passthru = old.passthru // { inherit goCache; };
            # Keep the compiler's new entries in a separate output. The package
            # check can reuse them without adding them to the runtime closure.
            outputs = [ "out" "compiled" ];
            meta = old.meta // { outputsToInstall = [ "out" ]; };
            preBuild = ''
              mkdir -p "$GOCACHE"
              tar -xf ${goCache} -C "$GOCACHE"
            '' + old.preBuild;
            postBuild = ''
              find "$GOCACHE" -type f -printf './%P\n' | sort > entries
              tar -tf ${goCache} | sort | comm -23 entries - > new-entries
              tar -cf "$compiled" -C "$GOCACHE" -T new-entries
            '';
          });
        }
        // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          vada-desktop = import ./nix/desktop.nix { inherit pkgs; rev = self.rev or "dirty"; };
        }
      );

      homeManagerModules.default = import ./nix/home-manager.nix { inherit self; };

      checks = forAllSystems (
        pkgs:
        let
          system = pkgs.stdenv.hostPlatform.system;
          vada = self.packages.${system}.default;
          # Stands in for the package where `open` is observed. It prints its own path, then its argv.
          argvStub = pkgs.writeShellScriptBin "vada" ''
            printf '%s\n' "$0" "$@"
          '';
          homeFor =
            vadaConfig:
            home-manager.lib.homeManagerConfiguration {
              inherit pkgs;
              modules = [
                self.homeManagerModules.default
                {
                  home.username = "example";
                  home.homeDirectory = "/home/example";
                  home.stateVersion = "25.05";
                  programs.tmux.enable = true;
                  programs.vada = {
                    enable = true;
                  }
                  // vadaConfig;
                }
              ];
            };
          local = homeFor { package = vada; };
          stubLocal = homeFor { package = argvStub; };
          stubRemote = homeFor {
            package = argvStub;
            remoteHost = "example-host";
          };
          withRoots = homeFor {
            package = vada;
            roots = [
              {
                path = "Work";
                depth = 2;
              }
              {
                path = "Shared Projects";
                depth = 1;
              }
            ];
          };
          withRoles = homeFor {
            package = vada;
            roles = {
              native = {
                harness = "codex";
                model = "gpt-6.3-astra";
              };
              engineer = {
                harness = "claude";
                model = "chatgpt/astra";
                effort = "medium";
                tools.allow = [ ];
              };
              reviewer = {
                harness = "claude";
                model = "opus";
                effort = "high";
                prompt = "Review the change.\nKeep it short.";
                tools = {
                  allow = [
                    "Read"
                    "Grep"
                  ];
                  deny = [ "Bash" ];
                };
              };
            };
          };
          # The import rehearsal needs the v0.107.0 schema in a sandbox without Git history.
          previousRelease = pkgs.fetchFromGitHub {
            owner = "joshsymonds";
            repo = "vada";
            rev = "6209018a2768a6d49625c65f5a3e407df643c94c";
            hash = "sha256-YyuW+VsVxyE34+tvY0rsj739lgzWQCtz0oUkwJvbIXI=";
          };
          localRootsFile = local.config.xdg.configFile."vada/roots".source or "";
          localRoleDefinitionsFile = local.config.xdg.configFile."vada/role-definitions.toml".source or "";
          localRolesFile = local.config.xdg.configFile."vada/roles.toml".source or "";
          withRolesFile = withRoles.config.xdg.configFile."vada/roles.toml".source or "";
        in
        {
          # Keep deployment builds free of tests. Home Manager and the embedded-page
          # check still exercise the default package that the fleet installs.
          package =
            assert !vada.doCheck;
            vada.overrideAttrs {
              outputs = [ "out" ];
              doCheck = true;
              nativeCheckInputs = [
                # TestNodeAgentServeCodexSocket runs a Python stub for the Codex app server.
                (pkgs.python3.withPackages (ps: [ ps.psycopg ]))
                pkgs.postgresql_18
                pkgs.sqlc
                pkgs.git
                pkgs.tmux
                pkgs.util-linux
              ];
              # The other checks already build and inspect the installed binaries.
              # Prepare the same embedded page, then compile and run the tests once.
              buildPhase = ''
                runHook preBuild
                tar -xf ${vada.compiled} -C "$GOCACHE"
              '';
              checkPhase = ''
                export TMUX_TMPDIR="$TMPDIR"
                # The sandbox runs several PostgreSQL clusters. Keep the Go
                # fixtures and binaries together because tests hard-link them.
                if [[ -w /dev/shm && $(stat -f -c %T /dev/shm) == tmpfs ]] &&
                   (( $(df -k --output=avail /dev/shm | tail -1) >= 5 * 1024 * 1024 )); then
                  probe=$(mktemp /dev/shm/vada.XXXXXXXX)
                  chmod +x "$probe"
                  if [[ -x "$probe" ]]; then
                    export TMPDIR=/dev/shm VADA_TEST_PG_TMPDIR=/dev/shm
                  fi
                  rm "$probe"
                fi
                echo "Test scratch: $TMPDIR"
                source internal/store/pgtest/scratch.sh
                # Test the packaged holder. Each daemon fixture hard-links its
                # own copy, so stage it on the same filesystem as the tests.
                VADA_TEST_HOLDER_DIR=$(mktemp -d)
                export VADA_TEST_HOLDER_DIR
                cp ${vada}/bin/vada "$VADA_TEST_HOLDER_DIR/"
                export GOFLAGS="$GOFLAGS -tags=libsqlite3 -parallel=$(pgtest_parallelism "$NIX_BUILD_CORES")"
                go test -p "$NIX_BUILD_CORES" -count=1 \
                  ./cmd/vada ./cmd/vadad ./internal/webui ./internal/store/postgres
                export VADA_TEST_PREVIOUS_POSTGRES=${previousRelease}/internal/store/postgres
                python3 -B -m unittest discover -s internal/store/postgres -p '*_test.py'
              '';
              installPhase = "touch $out";
            };

          home-manager = pkgs.runCommand "vada-home-manager-check" { } ''
            set -eu
            fail() { echo "Vada home-manager check: $*" >&2; exit 1; }

            tmuxConf=${local.config.xdg.configFile."tmux/tmux.conf".source}
            sourced=$(sed -n 's/^source-file //p' "$tmuxConf")
            [ -n "$sourced" ] || fail "generated tmux.conf sources no file"
            grep -qF "${local.config.home.profileDirectory}/bin/vada tree --client" "$sourced" \
              || fail "sourced file $sourced lacks ${local.config.home.profileDirectory}/bin/vada tree --client"

            for command in vada vadad; do
              [ -x "${local.config.home.path}/bin/$command" ] || fail "profile lacks $command"
            done
            [ -x ${local.config.home.path}/bin/p ] || fail "profile lacks p"

            localOut=$(${stubLocal.config.home.path}/bin/p two words "a b")
            expected=$(printf '%s\n' "${argvStub}/bin/vada" open two words "a b")
            [ "$localOut" = "$expected" ] || fail "local p printed [$localOut], want [$expected]"

            fakebin=$PWD/fakebin
            mkdir -p "$fakebin"
            cat > "$fakebin/ssh" <<'EOF'
            #!/bin/sh
            printf '%s\n' "$@" > "$SSH_LOG"
            EOF
            chmod +x "$fakebin/ssh"
            export SSH_LOG=$PWD/ssh.log
            export PATH=$fakebin:$PATH

            p_remote=${stubRemote.config.home.path}/bin/p
            "$p_remote" two words "a b"
            [ "$(wc -l < "$SSH_LOG")" -eq 3 ] || fail "ssh argv is [$(cat "$SSH_LOG")], want 3 arguments"
            [ "$(sed -n 1p "$SSH_LOG")" = -t ] || fail "ssh first argument is not -t"
            [ "$(sed -n 2p "$SSH_LOG")" = example-host ] || fail "ssh host is not example-host"
            remoteCmd=$(sed -n 3p "$SSH_LOG")
            remoteOut=$(PATH=${argvStub}/bin:$PATH sh -c "$remoteCmd")
            expected=$(printf '%s\n' "${argvStub}/bin/vada" open --remote two words "a b")
            [ "$remoteOut" = "$expected" ] || fail "remote command printed [$remoteOut], want [$expected]"

            rm -f "$SSH_LOG"

            [ -z "${localRootsFile}" ] || fail "configuration without roots writes an vada/roots file"
            printf '%s\n' '2 Work' '1 Shared Projects' > expectedRoots
            rootsFile=${withRoots.config.xdg.configFile."vada/roots".source}
            cmp -s "$rootsFile" expectedRoots || fail "roots file is [$(cat "$rootsFile")], want [2 Work, 1 Shared Projects]"

            [ -z "${localRoleDefinitionsFile}" ] || fail "configuration without roles writes an vada/role-definitions.toml file"
            [ -z "${localRolesFile}" ] || fail "configuration without roles writes an vada/roles.toml file"
            [ -z "${withRolesFile}" ] || fail "configuration with roles writes an vada/roles.toml file"

            roleDefinitions=${withRoles.config.xdg.configFile."vada/role-definitions.toml".source}
            status=0
            ${vada}/bin/vada roles --file "$roleDefinitions" > roles.out || status=$?
            [ "$status" -eq 0 ] || fail "vada roles --file $roleDefinitions exited $status"
            grep -qxF "role reviewer" roles.out || fail "vada roles prints no role reviewer"
            grep -qxF "role engineer" roles.out || fail "vada roles prints no role engineer"
            grep -qxF '  model: chatgpt/astra' roles.out || fail "Astra selector changed"
            grep -qxF '  effort: medium' roles.out || fail "missing engineer effort"
            grep -qxF '  tools.allow: none' roles.out || fail "explicit empty allow list was lost"
            roleField() {
              grep -qxF "  $1: $2" roles.out || fail "vada roles prints $1 as [$(sed -n "s/^  $1: //p" roles.out)], want [$2]"
            }
            roleField harness claude
            roleField harness codex
            roleField model opus
            roleField effort high
            roleField tools.allow Read,Grep
            roleField tools.deny Bash
            promptWant=$(printf '  prompt:\n    Review the change.\n    Keep it short.')
            promptGot=$(sed -n '/^role reviewer$/,/^  tools.allow:/p' roles.out | sed -n '/^  prompt:$/,$p' | sed '$d')
            [ "$promptGot" = "$promptWant" ] || fail "vada roles prints prompt as [$promptGot], want [$promptWant]"

            status=0
            "$p_remote" . 2>err || status=$?
            [ "$status" -eq 2 ] || fail "p . exited $status, want 2"
            [ -s err ] || fail "p . printed no refusal on stderr"
            [ ! -e "$SSH_LOG" ] || fail "p . reached ssh"

            touch $out
          '';

          # The binary must carry the built page's markers and not the committed stub, which go:embed would
          # otherwise ship when the preBuild copy into internal/webui/dist is missing.
          embeds-web-page = pkgs.runCommand "vada-embeds-web-page-check" { } ''
            set -eu
            bin=${vada}/bin/vada
            fail() { echo "Vada embed check: $*" >&2; exit 1; }

            if grep -qF 'built without the web page' "$bin"; then
              fail "$bin embeds the committed stub internal/webui/dist/index.html, not the built page"
            fi
            grep -qF '<script type="module" src="main.js"></script>' "$bin" \
              || fail "$bin lacks the bundle's entry script tag"
            grep -qF '<div id="app"></div>' "$bin" \
              || fail "$bin lacks the bundle's app mount point"

            touch $out
          '';
        }
      );

      devShells.x86_64-linux.android = androidPkgs.mkShell {
        packages = [
          androidComposition.androidsdk
          androidPkgs.gradle_9
          androidPkgs.jdk17
        ];
        VADA_MERMAID = import ./mermaid.nix androidPkgs;
        ANDROID_HOME = androidSdk;
        ANDROID_SDK_ROOT = androidSdk;
        JAVA_HOME = "${androidPkgs.jdk17}";
        # NixOS has no FHS aapt2, so Gradle must use the SDK's copy.
        GRADLE_OPTS = "-Dandroid.aapt2FromMavenOverride=${androidAapt2} -Dorg.gradle.project.android.aapt2FromMavenOverride=${androidAapt2}";
      };
    };
}
