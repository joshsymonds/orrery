# The test matrix needs the Go and database environment from devenv, without
# installing the developer tools, web dependencies and language servers.
let
  pkgs = (builtins.getFlake (toString ../.)).inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  inherit (import ../devenv-base.nix { inherit pkgs; config = {}; }) env;
in
pkgs.mkShell {
  inherit (env) GOFLAGS CGO_CFLAGS CGO_LDFLAGS GOCACHE GOMODCACHE ORRERY_REVIEW_TYPESCRIPT;
  packages = with pkgs; [
    go_1_27 git jq nodejs postgresql_18 procps ripgrep tmux util-linux
    (python3.withPackages (ps: [ ps.psycopg ]))
  ];
  shellHook = ''
    export SHELL=${pkgs.bashInteractive}/bin/bash
  '';
}
