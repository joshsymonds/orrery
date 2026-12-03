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
          Orrery name of the fleet controller. Its address is taken from `addresses`, and the node dials its relay.
        '';
      };

      host = lib.mkOption {
        type = lib.types.str;
        example = "laptop";
        description = ''
          Orrery name of this host. Its address is taken from `addresses`. It must not be `controller`.
        '';
      };

      addresses = lib.mkOption {
        type = lib.types.attrsOf lib.types.str;
        example = {
          controller = "100.64.0.1";
          laptop = "100.64.0.2";
        };
        description = ''
          Tailnet address of each host of the fleet, keyed by orrery name. The controller's address is included.
        '';
      };

      relayPort = lib.mkOption {
        type = lib.types.port;
        example = 7000;
        description = ''
          Port of the controller's relay. The node dials it at the controller's address.
        '';
      };

      agentPort = lib.mkOption {
        type = lib.types.port;
        example = 7001;
        description = ''
          Port in this host's address in hosts.toml, which the controller's relay matches by its host part. The node
          serves no listener on it.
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
        type = lib.types.str;
        example = "/run/secrets/orrery-fleet";
        description = ''
          File that holds the fleet secret each call must carry. Passed to the agent as `--secret-file`.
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
            assertion = node.host != node.controller;
            message = "programs.orrery.node.host must not be the controller: the controller is not its own node";
          }
        ];

        systemd.user.services.orrery-node = {
          Unit = {
            Description = "orrery node: agent of the fleet controller";
            StartLimitIntervalSec = 0;
          };

          Service = {
            ExecStart = lib.escapeShellArgs (
              [
                "${cfg.package}/bin/orrery"
                "node"
                "--controller"
                node.controller
                "--relay"
                "${node.addresses.${node.controller}}:${toString node.relayPort}"
              ]
              ++ lib.concatMap (root: [
                "--root"
                "${config.home.homeDirectory}/${root}"
              ]) node.roots
              ++ [
                "--holder-scope"
                node.holderScope
                "--secret-file"
                node.secretFile
              ]
              ++ lib.optionals (node.hostStatusCmd != null) [
                "--host-status-cmd"
                node.hostStatusCmd
              ]
            );
            Restart = "always";
            RestartSec = 5;
            OOMPolicy = "continue";
            Environment = [ "TMUX_TMPDIR=%t" ] ++ node.environment;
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
      type = lib.types.attrsOf lib.types.str;
      default = { };
      example = {
        planner = "opus-high-ro";
      };
      description = ''
        Agent each role runs under, keyed by role name. Written to
        `$XDG_CONFIG_HOME/orrery/roles.toml` (or `~/.config/orrery/roles.toml`),
        which orreryd reads for the agent of each role. Empty writes no roles file.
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

    xdg.configFile."orrery/roles.toml" = lib.mkIf (cfg.roles != { }) {
      source = (pkgs.formats.toml { }).generate "orrery-roles.toml" cfg.roles;
    };
  };
}
