{
  description = "orrery: tmux pane state for Claude Code sessions";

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
          # Only the release's own reviewed tool definitions are evaluated here.
          # No job checkout or worker-generated path enters either allowlist.
          fleetShell = import ./devenv-base.nix {
            inherit pkgs;
            config.devenv.root = "/work";
          };
          locked = (builtins.fromJSON (builtins.readFile ./devenv.lock)).nodes;
          modules = pkgs.fetchFromGitHub {
            inherit (locked.devenv.locked) owner repo rev;
            hash = locked.devenv.locked.narHash;
            name = "source";
          };
          tools = fleetShell.packages ++ [
            pkgs.bashInteractive
            pkgs.stdenv.cc
          ] ++ pkgs.stdenv.initialPath;
          runtimeRoots = map pkgs.lib.getBin tools ++ [
            pkgs.bash
            pkgs.coreutils
            pkgs.sqlite.dev
            pkgs.sqlite.out
          ];
          runtimeClosure = pkgs.closureInfo { rootPaths = runtimeRoots; };
          bootstrap = pkgs.closureInfo {
            rootPaths = runtimeRoots ++ [
              pkgs.nix
              pkgs.devenv
              pkgs.stdenv
              pkgs.bash
              pkgs.coreutils
              modules
              nixpkgs.outPath
              webNodeModules
            ] ++ fleetShell.packages;
          };
          entryFiles = [
            "devenv.lock"
            "devenv.yaml"
            "devenv.nix"
            "devenv-base.nix"
            "tui-shots.nix"
            "visual.nix"
            "nix/web-node-modules.nix"
            "web/package.json"
            "web/package-lock.json"
          ];
          entry = {
            System = pkgs.stdenv.hostPlatform.system;
            Entry = "devenv";
            Lock = builtins.hashFile "sha256" ./devenv.lock;
            Inputs = {
              Files = entryFiles;
              FileSHA256 = pkgs.lib.genAttrs entryFiles (name: builtins.hashFile "sha256" (./. + "/${name}"));
              Nix = "${pkgs.nix}";
              Devenv = "${pkgs.devenv}";
              Bash = "${pkgs.bash}";
              Coreutils = "${pkgs.coreutils}";
              Requisites = map toString runtimeRoots;
              Environment = {
                PATH = pkgs.lib.makeBinPath tools;
                inherit (fleetShell.env) GOFLAGS CGO_CFLAGS CGO_LDFLAGS;
              };
            };
          };
          fleetTools = pkgs.runCommand "fleet-tool-pins" { } ''
            mkdir "$out"
            cp ${bootstrap}/registration "$out/fleet-registration"
            ${pkgs.python3}/bin/python - "$out" <<'PY'
            import hashlib, json, os, stat, sys
            from pathlib import Path

            root = Path(sys.argv[1])
            spec = json.loads(Path("${pkgs.writeText "entry.json" (builtins.toJSON entry)}").read_text())
            inputs = spec.pop("Inputs")
            def digest(path):
                with open(path, "rb") as f:
                    return hashlib.file_digest(f, "sha256").hexdigest()
            inputs["NixSHA256"] = digest(inputs["Nix"] + "/bin/nix-store")
            inputs["RegistrationSHA256"] = digest(root / "fleet-registration")
            lines = (root / "fleet-registration").read_text().splitlines()
            store = {}
            i = 0
            while i < len(lines):
                algorithm, value = lines[i+1].split(":", 1)
                assert algorithm == "sha256"
                if len(value) == 52:
                    # Nix base32 prints the high bits of a little-endian hash first.
                    alphabet = "0123456789abcdfghijklmnpqrsvwxyz"
                    number = 0
                    for digit in value:
                        number = number * 32 + alphabet.index(digit)
                    value = number.to_bytes(32, "little").hex()
                store[lines[i]] = value
                assert len(store[lines[i]]) == 64
                i += 5 + int(lines[i+4])
            inputs["Store"] = store
            (root / "fleet-bootstrap").write_text(json.dumps(dict(spec, Inputs=inputs), sort_keys=True))

            # The runtime roots are a separate, explicit redistributable set.
            members = []
            directory, link = (1 << 31) | 0o700, (1 << 27) | 0o777
            def add(path, mode, data=b"", sha=None):
                members.append(dict(Path=path, Use="tool", Kind="tool", Mode=mode,
                                    SHA256=sha or hashlib.sha256(data).hexdigest()))
            def visit(path):
                mode = os.lstat(path).st_mode
                if stat.S_ISDIR(mode):
                    add(path[1:], directory)
                    for child in sorted(os.listdir(path)):
                        visit(os.path.join(path, child))
                elif stat.S_ISLNK(mode):
                    add(path[1:], link, os.fsencode(os.readlink(path)))
                else:
                    assert stat.S_ISREG(mode)
                    add(path[1:], 0o600 | (mode & 0o111), sha=digest(path))
            for name in ["bin", "nix", "nix/store"]:
                add(name, directory)
            for path in sorted(Path("${runtimeClosure}/store-paths").read_text().splitlines()):
                visit(path)
            for name in ["bash", "cat", "env", "mv"]:
                target = inputs["Bash" if name == "bash" else "Coreutils"] + "/bin/" + name
                add("bin/" + name, link, target.encode())
            add("bin/devenv", 0o700, b'#!/bin/sh\n[ "$#" = 1 ] && [ "$1" = print-dev-env ] || exit 1\nexec /tool/bin/cat /tool/devenv-env\n')
            snapshot = "".join(f"{k}='{v}'\nexport {k}\n" for k, v in sorted(inputs["Environment"].items()))
            add("devenv-env", 0o600, snapshot.encode())
            runtimeRecords = [dict(m) for m in members]
            # Reviewed release ceilings, independent of requesting worktrees.
            # Preserve Go struct order and compact encoding for the canonical section.
            def rule(profile, argv, report="", extra=(), reviewed=None):
                paths = ([report] if report else []) + list(extra) + ["test-artifacts/diagnostic.dump"]
                outputs = dict(Paths=paths, MaxBytes=268435456, Return="return", Dump="return")
                value = dict(Argv=argv, Outputs=outputs, Profile=profile, Redaction="local",
                             Report=report, Uses=["code", "comparison", "tool"])
                # Reviewed roles are optional and added last, so legacy rules keep their exact encoding.
                if reviewed is not None:
                    value["Reviewed"] = reviewed
                return value
            shell = ["scripts/in-devenv", "-c"]
            # Each Go recipe's approved names are explicit in nix/reviewed-go.json, never derived from project declarations.
            goReviewed = json.loads(Path("${./nix/reviewed-go.json}").read_text())
            goRules = [rule(name, ["go", "run", "./scripts/proofproject", "run", name], extra=[r["result"], *r["members"]],
                            reviewed=dict(Result=r["result"], Members=r["members"], Diagnostic="test-artifacts/diagnostic.dump"))
                       for name, r in goReviewed["recipes"].items()]
            # Each auxiliary recipe's approved command count is in nix/reviewed-aux.json. Each command publishes three serial
            # records in order: stdout, stderr, then its command record. The reviewed names are generated from that count.
            auxReviewed = json.loads(Path("${./nix/reviewed-aux.json}").read_text())
            auxRules = []
            for name, r in auxReviewed["recipes"].items():
                auxMembers = [f"{3 * c + k:06d}-{kind}" for c in range(r["commands"])
                              for k, kind in enumerate(["stdout", "stderr", "command"], start=1)]
                auxRules.append(rule(name, ["go", "run", "./scripts/proofproject", "run", name], extra=[r["result"], *auxMembers],
                                     reviewed=dict(Result=r["result"], Members=auxMembers, Diagnostic="test-artifacts/diagnostic.dump")))
            # Each variable recipe's approved result and single member are explicit in nix/reviewed-variable.json, never derived
            # from project declarations.
            variableReviewed = json.loads(Path("${./nix/reviewed-variable.json}").read_text())
            variableRules = [rule(name, ["go", "run", "./scripts/proofproject", "run", name], extra=[r["result"], *r["members"]],
                                  reviewed=dict(Result=r["result"], Members=r["members"], Diagnostic="test-artifacts/diagnostic.dump"))
                             for name, r in variableReviewed["recipes"].items()]
            transfer = dict(Rules=[
                rule("check", shell + ["just check"], "test-artifacts/check.json"),
                rule("check_changed", shell + ["just check-changed"], "test-artifacts/check-changed.json"),
                rule("capture", shell + ["go test -count=1 -v -run 'TestFleetR9_' ./internal/... ./cmd/..."]),
                rule("command", ["just", "check-changed"]),
                # Reviewed recipe: its separate result and the serial stdout, stderr and command records of its two members.
                # The result and members return to the reviewer; the diagnostic dump stays local.
                rule("repository", ["go", "run", "./scripts/proofproject", "run", "repository"], extra=[
                    "test-artifacts/repository.json", "000001-stdout", "000002-stderr", "000003-command",
                    "000004-stdout", "000005-stderr", "000006-command",
                ], reviewed=dict(Result="test-artifacts/repository.json", Members=[
                    "000001-stdout", "000002-stderr", "000003-command",
                    "000004-stdout", "000005-stderr", "000006-command",
                ], Diagnostic="test-artifacts/diagnostic.dump")),
            ] + goRules + auxRules + variableRules, Version="orrery-transfer/1")
            # The runtime records are the release's Members. Building the transfer section must leave them exactly as built.
            assert all(isinstance(m, dict) for m in members) and members == runtimeRecords, "transfer section overwrote runtime records"
            deployment = json.loads(Path("${./nix/deployment.json}").read_text())
            disclosure = dict(spec, Members=members, Transfer=transfer, Deployment=deployment)
            (root / "fleet-disclosure").write_text(json.dumps(disclosure, separators=(",", ":")))
            PY
          '';

          # The web page is bundled before the Go build and replaces the committed stub in the build's own copy of
          # internal/webui/dist, so the binary embeds the built page. scripts/build-web.sh is the one bundle command.
          # nixpkgs' buildGoModule takes its toolchain from the `go` it was called with, so the per-call `go` alone
          # leaves the build on the default Go; the override makes the toolchain go_1_27 as well.
          compiled = (pkgs.buildGoModule.override { go = pkgs.go_1_27; }) {
            pname = "orrery";
            version = "0.0.0";
            src = ./.;
            go = pkgs.go_1_27;
            vendorHash = "sha256-f+Vmpxo6LYeJP2PvnGVsBA96KHPE99EgYqUkjYKbbTQ=";
            # Only the package builds the page. Vendoring runs without Mermaid or the web toolchain.
            overrideModAttrs = _: { preBuild = ""; };
            subPackages = [
              "cmd/orrery"
              "cmd/orreryd"
            ];
            # The store's SQLite driver builds the pre-update hook it records epic writes with only under
            # sqlite_preupdate_hook (internal/store/needs_preupdate_hook.go), and libsqlite3 links nixpkgs' SQLite, which
            # is built with that hook, in place of the amalgamation the driver bundles.
            tags = [
              "sqlite_preupdate_hook"
              "libsqlite3"
            ];
            buildInputs = [ pkgs.sqlite ];
            nativeBuildInputs = [ pkgs.esbuild ];
            ORRERY_MERMAID = import ./mermaid.nix pkgs;
            nativeCheckInputs = [
              # TestNodeAgentServeCodexSocket runs a Python stub for the Codex app server.
              pkgs.python3
              pkgs.git
              pkgs.python3
              pkgs.tmux
              pkgs.util-linux
            ];
            preBuild = ''
              ln -s ${webNodeModules}/node_modules web/node_modules
              bash scripts/build-web.sh web/build/page
              cp -r web/build/page/. internal/webui/dist/
            '';
            # The tests build orrery themselves (cmd/orreryd's TestMain), and that go build reads the tag from GOFLAGS.
            preCheck = ''
              export TMUX_TMPDIR="$TMPDIR"
              export GOFLAGS="$GOFLAGS -tags=sqlite_preupdate_hook,libsqlite3"
            '';
            # The default check covers only subPackages, so the webui tests run here against the embedded page.
            postCheck = ''
              go test ./internal/webui
            '' + pkgs.lib.optionalString pkgs.stdenv.isLinux ''
              go test ./cmd/orrery-fleet-worker
            '';
            # The cold Linux bootstrap accepts only standalone, non-PIE ELF images.
            postBuild = pkgs.lib.optionalString pkgs.stdenv.isLinux ''
              CGO_ENABLED=0 go build -buildmode=exe -o "$GOPATH/bin/orrery-fleet-worker" ./cmd/orrery-fleet-worker
              GOFLAGS="" go build -trimpath -tags=sqlite_preupdate_hook,netgo,osusergo -buildmode=exe -ldflags="-s -w -linkmode external -extldflags '-static -L${pkgs.glibc.static}/lib'" -o "$TMPDIR/owner" ./cmd/orrery-fleet-owner
            '';
            # Measure final bytes after stripping. The standalone runner needs
            # no preinstalled Nix store on a cold guest.
            postFixup = pkgs.lib.optionalString pkgs.stdenv.isLinux ''
              install -Dm755 ${pkgs.pkgsStatic.bubblewrap}/bin/bwrap "$out/libexec/orrery/bwrap"
              install -Dm755 "$TMPDIR/owner" "$out/libexec/orrery/orrery-fleet-owner-bootstrap"
              ln "$out/libexec/orrery/orrery-fleet-owner-bootstrap" "$out/libexec/orrery/orrery-fleet-owner-read"
              helper=$(sha256sum < "$out/bin/orrery-fleet-worker")
              runner=$(sha256sum < "$out/libexec/orrery/bwrap")
              printf 'orrery-fleet-runtime-v1 %s %s %s %s %s\n' \
                '${pkgs.stdenv.hostPlatform.system}' 1 "$(cat "$out/share/orrery/commit")" \
                "''${helper%% *}" "''${runner%% *}" > "$out/share/orrery/fleet-runtime"
            '';
            # The build records the commit it was built from, one line with the full commit id, or an empty file for a
            # tree with no commit, such as a dirty one. A release's update step reads it beside a running unit's exe
            # (releasestep.BuildCommitFile) to check that the unit runs a build that holds the released commit.
            postInstall =
              let
                commit = if self ? rev then self.rev + "\n" else "";
              in
              ''
                mkdir -p "$out/share/orrery"
                printf '%s' ${pkgs.lib.escapeShellArg commit} > "$out/share/orrery/commit"
              '';
          };
        in
        {
          # Keep buildGoModule's compiler-reference check on the executables.
          # Only the fleet closure metadata intentionally names the Go compiler.
          default = if !pkgs.stdenv.hostPlatform.isLinux then compiled else
            pkgs.runCommand compiled.name { } ''
              cp -a ${compiled} "$out"
              chmod u+w "$out/share/orrery" "$out/share/orrery/fleet-runtime"
              cp ${fleetTools}/fleet-* "$out/share/orrery/"
              for file in ${pkgs.lib.escapeShellArgs entryFiles}; do
                install -Dm444 "${./.}/$file" "$out/share/orrery/entry/$file"
              done
              bootstrap=$(sha256sum < "$out/share/orrery/fleet-bootstrap")
              disclosure=$(sha256sum < "$out/share/orrery/fleet-disclosure")
              printf '%s %s\n' "''${bootstrap%% *}" "''${disclosure%% *}" >> "$out/share/orrery/fleet-runtime"
            '';
        }
        // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          orrery-desktop = import ./nix/desktop.nix { inherit pkgs; rev = self.rev or "dirty"; };
        }
      );

      homeManagerModules.default = import ./nix/home-manager.nix { inherit self; };

      checks = forAllSystems (
        pkgs:
        let
          system = pkgs.stdenv.hostPlatform.system;
          orrery = self.packages.${system}.default;
          # Stands in for the package where `open` is observed. It prints its own path, then its argv.
          argvStub = pkgs.writeShellScriptBin "orrery" ''
            printf '%s\n' "$0" "$@"
          '';
          homeFor =
            orreryConfig:
            home-manager.lib.homeManagerConfiguration {
              inherit pkgs;
              modules = [
                self.homeManagerModules.default
                {
                  home.username = "example";
                  home.homeDirectory = "/home/example";
                  home.stateVersion = "25.05";
                  programs.tmux.enable = true;
                  programs.orrery = {
                    enable = true;
                  }
                  // orreryConfig;
                }
              ];
            };
          local = homeFor { package = orrery; };
          stubLocal = homeFor { package = argvStub; };
          stubRemote = homeFor {
            package = argvStub;
            remoteHost = "example-host";
          };
          withRoots = homeFor {
            package = orrery;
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
            package = orrery;
            roles = {
              director.harness = "claude";
              native = {
                harness = "codex";
                model = "gpt-6.3-astra";
              };
              writer = {
                harness = "claude";
                model = "chatgpt/astra";
                effort = "medium";
                writer_guide = "Prefer for substantial changes.";
                tools.allow = [ ];
              };
              planner = {
                harness = "claude";
                model = "opus";
                effort = "high";
                prompt = "Plan the change.\nKeep it small.";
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
          localRootsFile = local.config.xdg.configFile."orrery/roots".source or "";
          localRoleDefinitionsFile = local.config.xdg.configFile."orrery/role-definitions.toml".source or "";
          localRolesFile = local.config.xdg.configFile."orrery/roles.toml".source or "";
          withRolesFile = withRoles.config.xdg.configFile."orrery/roles.toml".source or "";
        in
        {
          package = self.packages.${system}.default;

          home-manager = pkgs.runCommand "orrery-home-manager-check" { } ''
            set -eu
            fail() { echo "orrery home-manager check: $*" >&2; exit 1; }

            tmuxConf=${local.config.xdg.configFile."tmux/tmux.conf".source}
            sourced=$(sed -n 's/^source-file //p' "$tmuxConf")
            [ -n "$sourced" ] || fail "generated tmux.conf sources no file"
            grep -qF "${local.config.home.profileDirectory}/bin/orrery tree --client" "$sourced" \
              || fail "sourced file $sourced lacks ${local.config.home.profileDirectory}/bin/orrery tree --client"

            [ -x ${local.config.home.path}/bin/orrery ] || fail "profile lacks orrery"
            [ -x ${local.config.home.path}/bin/p ] || fail "profile lacks p"

            localOut=$(${stubLocal.config.home.path}/bin/p two words "a b")
            expected=$(printf '%s\n' "${argvStub}/bin/orrery" open two words "a b")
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
            expected=$(printf '%s\n' "${argvStub}/bin/orrery" open --remote two words "a b")
            [ "$remoteOut" = "$expected" ] || fail "remote command printed [$remoteOut], want [$expected]"

            rm -f "$SSH_LOG"

            [ -z "${localRootsFile}" ] || fail "configuration without roots writes an orrery/roots file"
            printf '%s\n' '2 Work' '1 Shared Projects' > expectedRoots
            rootsFile=${withRoots.config.xdg.configFile."orrery/roots".source}
            cmp -s "$rootsFile" expectedRoots || fail "roots file is [$(cat "$rootsFile")], want [2 Work, 1 Shared Projects]"

            [ -z "${localRoleDefinitionsFile}" ] || fail "configuration without roles writes an orrery/role-definitions.toml file"
            [ -z "${localRolesFile}" ] || fail "configuration without roles writes an orrery/roles.toml file"
            [ -z "${withRolesFile}" ] || fail "configuration with roles writes an orrery/roles.toml file"

            roleDefinitions=${withRoles.config.xdg.configFile."orrery/role-definitions.toml".source}
            status=0
            ${orrery}/bin/orrery roles --file "$roleDefinitions" > roles.out || status=$?
            [ "$status" -eq 0 ] || fail "orrery roles --file $roleDefinitions exited $status"
            grep -qxF "role planner" roles.out || fail "orrery roles prints no role planner"
            grep -qxF "role writer" roles.out || fail "orrery roles prints no role writer"
            [ "$(grep -cxF '  writer_guide:' roles.out)" -eq 1 ] || fail "expected guidance for the writer alone"
            grep -qxF '    Prefer for substantial changes.' roles.out || fail "missing writer guidance"
            grep -qxF '  model: chatgpt/astra' roles.out || fail "Astra selector changed"
            grep -qxF '  effort: medium' roles.out || fail "missing writer effort"
            grep -qxF '  tools.allow: none' roles.out || fail "explicit empty allow list was lost"
            grep -qxF '  director: (none)' roles.out || fail "director must inherit the harness settings"
            roleField() {
              grep -qxF "  $1: $2" roles.out || fail "orrery roles prints $1 as [$(sed -n "s/^  $1: //p" roles.out)], want [$2]"
            }
            roleField harness claude
            roleField harness codex
            grep -qF "  director: codex app-server config:" roles.out || fail "missing native Director launch"
            roleField model opus
            roleField effort high
            roleField tools.allow Read,Grep
            roleField tools.deny Bash
            promptWant=$(printf '  prompt:\n    Plan the change.\n    Keep it small.')
            promptGot=$(sed -n '/^role planner$/,/^  tools.allow:/p' roles.out | sed -n '/^  prompt:$/,$p' | sed '$d')
            [ "$promptGot" = "$promptWant" ] || fail "orrery roles prints prompt as [$promptGot], want [$promptWant]"

            status=0
            "$p_remote" . 2>err || status=$?
            [ "$status" -eq 2 ] || fail "p . exited $status, want 2"
            [ -s err ] || fail "p . printed no refusal on stderr"
            [ ! -e "$SSH_LOG" ] || fail "p . reached ssh"

            touch $out
          '';

          # The binary must carry the built page's markers and not the committed stub, which go:embed would
          # otherwise ship when the preBuild copy into internal/webui/dist is missing.
          embeds-web-page = pkgs.runCommand "orrery-embeds-web-page-check" { } ''
            set -eu
            bin=${orrery}/bin/orrery
            fail() { echo "orrery embed check: $*" >&2; exit 1; }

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
        ORRERY_MERMAID = import ./mermaid.nix androidPkgs;
        ANDROID_HOME = androidSdk;
        ANDROID_SDK_ROOT = androidSdk;
        JAVA_HOME = "${androidPkgs.jdk17}";
        # NixOS has no FHS aapt2, so Gradle must use the SDK's copy.
        GRADLE_OPTS = "-Dandroid.aapt2FromMavenOverride=${androidAapt2} -Dorg.gradle.project.android.aapt2FromMavenOverride=${androidAapt2}";
      };
    };
}
