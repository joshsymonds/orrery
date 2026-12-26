{ pkgs, ... }:

{
  imports = [
    ./devenv-base.nix
  ];

  # Debugger and language servers are only needed in the developer shell.
  packages = [
    pkgs.delve
    pkgs.gopls
    pkgs.nixd
    pkgs.pyright
    pkgs.typescript-language-server
  ];

  profiles.tui-shots.module = ./tui-shots.nix;
  profiles.visual.module = ./visual.nix;
}
