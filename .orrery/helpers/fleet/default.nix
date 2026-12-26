# The trusted fleet helper with this project's inventory, as one store path that every host has.
# Build it from an approved revision, never from the Candidate it is going to ship:
#   nix-build --option post-build-hook '' .orrery/helpers/fleet
# docs/delivery/orrery-fleet.md describes the commands and what is still to be configured.
let
  root = ../../..;
  lock = builtins.fromJSON (builtins.readFile (root + "/flake.lock"));
  nixpkgs = lock.nodes.${lock.nodes.root.inputs.nixpkgs}.locked;
in
{
  pkgs ? import (builtins.fetchTarball {
    url = "https://github.com/NixOS/nixpkgs/archive/${nixpkgs.rev}.tar.gz";
    sha256 = nixpkgs.narHash;
  }) { },
}:
pkgs.runCommand "orrery-fleet"
  {
    src = pkgs.lib.fileset.toSource {
      inherit root;
      fileset = pkgs.lib.fileset.unions [
        (pkgs.lib.fileset.fileFilter (file: file.hasExt "go") (root + "/scripts/delivery/fleet"))
        (root + "/internal/redact")
      ];
    };
    nativeBuildInputs = [ pkgs.go_1_27 ];
    env.CGO_ENABLED = "0";
  }
  ''
    cp -r "$src" source
    chmod -R u+w source
    cd source
    export HOME="$TMPDIR" GOTOOLCHAIN=local GOFLAGS="-trimpath -buildvcs=false"
    # The helper needs only the standard library, so it is built without the module's dependencies.
    printf 'module github.com/joshsymonds/orrery\n\ngo 1.27\n' > go.mod
    mkdir -p "$out/bin" "$out/libexec" "$out/share"
    go build -o "$out/libexec/orrery-fleet" ./scripts/delivery/fleet
    cp ${./fleet.json} "$out/share/fleet.json"
    cat > "$out/bin/orrery-fleet" <<EOF_WRAPPER
    #!${pkgs.runtimeShell}
    exec "$out/libexec/orrery-fleet" --config "$out/share/fleet.json" "\$@"
    EOF_WRAPPER
    chmod +x "$out/bin/orrery-fleet"
    # Exit 3 refuses an operation that nobody recorded, which needs a readable inventory entry.
    for host in vermissian ultraviolet gnomon; do
      code=0
      "$out/bin/orrery-fleet" --host "$host" status none || code=$?
      [ "$code" -eq 3 ]
    done
  ''
