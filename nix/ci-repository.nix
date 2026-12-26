# Use the same tools, build flags and web dependencies as the developer shell.
let
  pkgs = (builtins.getFlake (toString ../.)).inputs.nixpkgs.legacyPackages.${builtins.currentSystem};
  base = import ../devenv-base.nix {
    inherit pkgs;
    config.devenv.root = toString ../.;
  };
in
pkgs.mkShell (base.env // {
  inherit (base) packages;
  shellHook = base.enterShell;
  ORRERY_CI_REPOSITORY = "1";
})
