# Prepare the coordinated helpers without installing or activating anything.
let
  root = ../../..;
  lock = builtins.fromJSON (builtins.readFile (root + "/flake.lock"));
  nixpkgs = lock.nodes.${lock.nodes.root.inputs.nixpkgs}.locked;
  pkgs = import (builtins.fetchTarball {
    url = "https://github.com/NixOS/nixpkgs/archive/${nixpkgs.rev}.tar.gz";
    sha256 = nixpkgs.narHash;
  }) { };
  fleet = import ./default.nix { inherit pkgs; };
  probes = root + "/scripts/delivery/probes";
  db = root + "/internal/store/postgres";
  files = [
    ./vada-site
    ./fleet.json
    (probes + "/vada-probe")
    (probes + "/coordinated.py")
    (probes + "/joint.py")
  ] ++ map (name: db + "/${name}") [
    "cutover.py" "serving.py" "cutover.sh" "copy_rows.sh" "provision.sh" "fingerprint.sql"
    "baseline.sql" "changes.sql" "roles.sql"
  ];
in
pkgs.runCommand "vada-joint" {
  src = pkgs.lib.fileset.toSource { inherit root; fileset = pkgs.lib.fileset.unions files; };
} ''
  mkdir -p "$out/bin"
  ln -s "${fleet}/libexec/vada-fleet" "$out/bin/vada-fleet"
  cat > "$out/bin/vada-joint" <<WRAPPER
  #!${pkgs.runtimeShell}
  export PATH=${pkgs.postgresql_18}/bin:/run/wrappers/bin:/run/current-system/sw/bin:/etc/profiles/per-user/joshsymonds/bin
  exec ${pkgs.python3}/bin/python3 -I -B "$src/scripts/delivery/probes/joint.py" "\$@"
  WRAPPER
  chmod +x "$out/bin/vada-joint"
''
