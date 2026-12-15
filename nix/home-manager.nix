{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.programs.orrery;

  # The plugin runs orrery through the profile's bin/orrery, which always points at the installed build, so a running
  # tmux server's bindings and hooks keep working after an upgrade removes the build they were printed from.
  tmuxConf = pkgs.runCommand "orrery-tmux.conf" { } ''
    ${cfg.package}/bin/orrery tmux-conf --binary ${config.home.profileDirectory}/bin/orrery > $out
  '';

  # A role's table in the role file: the keys it sets and no others, so an unset field is left out. An allow list that is
  # set but empty stays, since an empty allow list allows no tool, which is not the same as an unset one.
  roleTable =
    role:
    let
      tools =
        lib.optionalAttrs (role.tools.allow != null) { inherit (role.tools) allow; }
        // lib.optionalAttrs (role.tools.deny != [ ]) { inherit (role.tools) deny; };
    in
    lib.filterAttrs (_: value: value != null) (
      {
        inherit (role) harness model effort prompt writer_guide;
      }
      // lib.optionalAttrs (tools != { }) { inherit tools; }
    );

  p = pkgs.writeShellScriptBin "p" (
    if cfg.remoteHost == null then
      ''
        exec ${cfg.package}/bin/orrery open "$@"
      ''
    else
      ''
        if [ "$#" -eq 1 ] && [ "$1" = . ]; then
          echo "p: . is local only; run it on the host itself" >&2
          exit 2
        fi
        remote=""
        for arg in "$@"; do
          remote="$remote $(printf '%q' "$arg")"
        done
        exec ssh -t ${lib.escapeShellArg cfg.remoteHost} "orrery open --remote$remote"
      ''
  );

  # The fleet section is a module of its own, so its options and the orrery-node unit sit beside programs.orrery's
  # without changing its config. Its options describe the fleet, and the unit derives every flag the agent takes from
  # them, so a configuration names no flag.
  fleet = {
    options.programs.orrery.node = {
      enable = lib.mkEnableOption "the orrery node, the agent of the fleet controller, as the orrery-node user service";

      controller = lib.mkOption {
        type = lib.types.str;
        example = "controller";
        description = ''
          Orrery name of the fleet controller, in both forms. The remote form takes the controller's address from
          `addresses` and dials its relay. The controller form is the controller's own node, which dials
          `sessionSocket`.
        '';
      };

      host = lib.mkOption {
        type = lib.types.str;
        example = "laptop";
        description = ''
          Orrery name of this host. The remote form takes its address from `addresses` and must not be `controller`.
          The controller form runs on the controller's machine, so it must be `controller`.
        '';
      };

      sessionSocket = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/home/controller/.local/state/orrery/sessions.sock";
        description = ''
          Absolute path of the controller's `sessions.sock`. Set, this is the controller form, for a node on the
          controller's own machine: the node dials the socket directly, with no relay and no secret. Passed to the agent
          as `--session-socket`. Unset, this is the remote form, which needs `addresses`, `relayPort`, `agentPort` and
          `secretFile`.
        '';
      };

      addresses = lib.mkOption {
        type = lib.types.nullOr (lib.types.attrsOf lib.types.str);
        default = null;
        example = {
          controller = "100.64.0.1";
          laptop = "100.64.0.2";
        };
        description = ''
          Remote form only, which requires it. Tailnet address of each host of the fleet, keyed by orrery name. The
          controller's address is included, and the node dials its relay there.
        '';
      };

      relayPort = lib.mkOption {
        type = lib.types.nullOr lib.types.port;
        default = null;
        example = 7000;
        description = ''
          Remote form only, which requires it. Port of the controller's relay. The node dials it at the controller's
          address.
        '';
      };

      agentPort = lib.mkOption {
        type = lib.types.nullOr lib.types.port;
        default = null;
        example = 7001;
        description = ''
          Remote form only, which requires it. Port in this host's address in hosts.toml, which the controller's relay
          matches by its host part. The node serves no listener on it.
        '';
      };

      roots = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [ "Work" ];
        description = ''
          Folders under the home directory whose subfolders the agent reports, in order. Each is passed to the agent as
          a `--root` under the home directory.
        '';
      };

      holderScope = lib.mkOption {
        type = lib.types.str;
        default = "/run/current-system/sw/bin/systemd-run";
        example = "/run/current-system/sw/bin/systemd-run";
        description = ''
          Absolute path of `systemd-run`, which runs each holder in its own user scope. Passed to the agent as
          `--holder-scope`.
        '';
      };

      secretFile = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/secrets/orrery-fleet";
        description = ''
          Remote form only, which requires it. File that holds the fleet secret each call must carry. Passed to the
          agent as `--secret-file`. The controller form takes no secret.
        '';
      };

      hostStatusCmd = lib.mkOption {
        type = lib.types.nullOr lib.types.str;
        default = null;
        example = "/run/current-system/sw/bin/tmux-status";
        description = ''
          Absolute path of the host's status command (`tmux-status --json`), which the agent runs for the stats of its
          health. Passed to the agent as `--host-status-cmd`, as `orrery serve`'s `--host-status-cmd` takes it. Unset,
          the agent sends its health with no stats.
        '';
      };

      environment = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
        example = [ "PATH=/run/current-system/sw/bin" ];
        description = ''
          Extra `Environment` entries of the orrery-node unit, after its `TMUX_TMPDIR`, such as `PATH=...`.
        '';
      };
    };

    config = lib.mkIf cfg.node.enable (
      let
        node = cfg.node;
      in
      {
        assertions = [
          {
            assertion = node.sessionSocket != null || node.host != node.controller;
            message =
              "programs.orrery.node.host must not be the controller in the remote form: "
              + "the controller's own node sets programs.orrery.node.sessionSocket instead";
          }
          {
            assertion = node.sessionSocket == null || node.host == node.controller;
            message =
              "programs.orrery.node.host must be the controller in the controller form, "
              + "which runs on the controller's own machine (programs.orrery.node.sessionSocket is set)";
          }
        ]
        ++ map (option: {
          assertion = node.sessionSocket != null || node.${option} != null;
          message =
            "programs.orrery.node.${option} must be set in the remote form, "
            + "which has no programs.orrery.node.sessionSocket";
        }) [
          "secretFile"
          "addresses"
          "relayPort"
          "agentPort"
        ];

        # Nodes already permit rooted reads under their own configuration.
        # Keep both the launcher and its approved digest in the Nix closure.
        xdg.configFile."orrery/proof-tools" = lib.mkIf pkgs.stdenv.isLinux {
          source = "${pkgs.bubblewrap}/bin";
        };

        systemd.user.services.orrery-node = {
          Unit = {
            Description = "orrery node: agent of the fleet controller";
            StartLimitIntervalSec = 0;
          };

          Service = {
            ExecStart = lib.escapeShellArgs (
              (
                if node.sessionSocket != null then
                  [
                    "${cfg.package}/bin/orrery"
                    "node"
                    "--controller"
                    node.controller
                    "--session-socket"
                    node.sessionSocket
                  ]
                else
                  [
                    "${cfg.package}/bin/orrery"
                    "node"
                    "--controller"
                    node.controller
                    "--relay"
                    "${node.addresses.${node.controller}}:${toString node.relayPort}"
                    "--secret-file"
                    node.secretFile
                  ]
              )
              ++ lib.concatMap (root: [
                "--root"
                "${config.home.homeDirectory}/${root}"
              ]) node.roots
              ++ [
                "--holder-scope"
                node.holderScope
              ]
              ++ lib.optionals (node.hostStatusCmd != null) [
                "--host-status-cmd"
                node.hostStatusCmd
              ]
            );
            Restart = "always";
            RestartSec = 5;
            OOMPolicy = "continue";
            Environment =
              [ "TMUX_TMPDIR=%t" ]
              ++ lib.optional pkgs.stdenv.isLinux "ORRERY_PROOF_BWRAP=${config.xdg.configHome}/orrery/proof-tools/bwrap"
              ++ node.environment;
            EnvironmentFile = lib.optional pkgs.stdenv.isLinux (
              pkgs.runCommand "orrery-proof-launcher.env" { } ''
                digest=$(sha256sum ${pkgs.bubblewrap}/bin/bwrap | cut -d' ' -f1)
                printf 'ORRERY_PROOF_BWRAP_SHA256=%s\n' "$digest" > "$out"
              ''
            );
          };

          Install.WantedBy = [ "default.target" ];
        };
      }
    );
  };
in
{
  imports = [ fleet ];

  options.programs.orrery = {
    enable = lib.mkEnableOption "orrery, tmux pane state for Claude Code sessions";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "orrery's packages.<system>.default";
      description = "The orrery package to install and run.";
    };

    remoteHost = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "dev-box";
      description = ''
        SSH host that `p` opens sessions on, through `orrery open --remote`.
        When null, `p` runs `orrery open` locally.
      '';
    };

    roots = lib.mkOption {
      type = lib.types.listOf (
        lib.types.submodule {
          options = {
            path = lib.mkOption {
              type = lib.types.str;
              example = "Work";
              description = "Directory relative to the home directory.";
            };

            depth = lib.mkOption {
              type = lib.types.ints.positive;
              example = 2;
              description = "Levels of subdirectories below `path` that the intent picker lists.";
            };
          };
        }
      );
      default = [ ];
      example = [
        {
          path = "Work";
          depth = 2;
        }
      ];
      description = ''
        Directory trees the intent picker lists. For each root, `p` lists its
        subdirectories down to `depth` levels, after the directories `orrery`
        already knows from its sessions, archive and store, and the children
        of `~/Personal`, capped at 300 entries. Written to
        `$XDG_CONFIG_HOME/orrery/roots` (or `~/.config/orrery/roots`), which
        `orrery open` and the tree's `N` read. Empty writes no roots file.
      '';
    };

    roles = lib.mkOption {
      type = lib.types.attrsOf (
        lib.types.submodule {
          options = {
            harness = lib.mkOption {
              type = lib.types.enum [ "claude" "codex" ];
              example = "claude";
              description = ''
                Harness the role's sessions run through. Required.
              '';
            };

            model = lib.mkOption {
              type = lib.types.nullOr lib.types.str;
              default = null;
              example = "opus";
              description = ''
                Model the role's sessions run with. Unset, the harness's own default, and the key is left out of the
                role file.
              '';
            };

            effort = lib.mkOption {
              type = lib.types.nullOr lib.types.str;
              default = null;
              example = "high";
              description = ''
                Effort the role's sessions run with. Unset, the harness's own default, and the key is left out of the
                role file.
              '';
            };

            prompt = lib.mkOption {
              type = lib.types.nullOr lib.types.str;
              default = null;
              example = "Plan the change and name each step.";
              description = ''
                Prompt the role's sessions start with. Unset, the role's default prompt, and the key is left out of the
                role file.
              '';
            };

            writer_guide = lib.mkOption {
              type = lib.types.nullOr lib.types.nonEmptyStr;
              default = null;
              example = "Prefer for substantial changes.";
              description = ''
                Offer this profile as a writer with this selection guidance. Unset leaves it out of the writer choices.
              '';
            };

            tools = lib.mkOption {
              default = { };
              description = ''
                The tools the role may use. Unset lists are left out of the role file.
              '';
              type = lib.types.submodule {
                options = {
                  allow = lib.mkOption {
                    type = lib.types.nullOr (lib.types.listOf lib.types.str);
                    default = null;
                    example = [
                      "Read"
                      "Grep"
                    ];
                    description = ''
                      Tools the role may use. Unset, every tool is allowed, and the key is left out of the role file. Set
                      to an empty list, no tool is allowed.
                    '';
                  };

                  deny = lib.mkOption {
                    type = lib.types.listOf lib.types.str;
                    default = [ ];
                    example = [ "Bash" ];
                    description = ''
                      Tools the role may not use, even when `allow` lists them. Empty leaves the key out of the role
                      file.
                    '';
                  };
                };
              };
            };
          };
        }
      );
      default = { };
      example = {
        planner = {
          harness = "claude";
          model = "opus";
          effort = "high";
          tools.deny = [ "Bash" ];
        };
      };
      description = ''
        Roles the orrery engine runs, keyed by role name. Each role names its harness, and may name its model, effort,
        prompt, tools and writer guidance. Written to `$XDG_CONFIG_HOME/orrery/role-definitions.toml` (or
        `~/.config/orrery/role-definitions.toml`), which `orrery roles` and orreryd read. Unset fields are left out of
        the file. Empty writes no role file.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    home.packages = [
      cfg.package
      p
    ];

    programs.tmux.extraConfig = "source-file ${tmuxConf}";

    # A switch sources the plugin into every running tmux server of the user, which a source again leaves as one source
    # does, so each server takes the new bindings and hooks without a restart. Activation can run without the user's
    # TMUX_TMPDIR (NixOS runs it as a system service), so the servers are found by their sockets under both places tmux
    # puts them: $XDG_RUNTIME_DIR (or /run/user/UID) and $TMPDIR (or /tmp).
    home.activation.orreryTmuxPlugin = lib.hm.dag.entryAfter [ "writeBoundary" ] ''
      orreryUid="$(${pkgs.coreutils}/bin/id -u)"
      for orrerySocket in "''${XDG_RUNTIME_DIR:-/run/user/$orreryUid}/tmux-$orreryUid"/* "''${TMPDIR:-/tmp}/tmux-$orreryUid"/*; do
        if [ -S "$orrerySocket" ] && ${pkgs.tmux}/bin/tmux -S "$orrerySocket" info >/dev/null 2>&1; then
          run ${pkgs.tmux}/bin/tmux -S "$orrerySocket" source-file ${tmuxConf} || true
        fi
      done
    '';

    xdg.configFile."orrery/roots" = lib.mkIf (cfg.roots != [ ]) {
      text = lib.concatMapStrings (root: "${toString root.depth} ${root.path}\n") cfg.roots;
    };

    xdg.configFile."orrery/role-definitions.toml" = lib.mkIf (cfg.roles != { }) {
      source = (pkgs.formats.toml { }).generate "orrery-role-definitions.toml" (
        lib.mapAttrs (_: roleTable) cfg.roles
      );
    };
  };
}
