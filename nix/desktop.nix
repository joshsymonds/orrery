{ pkgs, rev }:
let
  id = "io.github.joshsymonds.Orrery";
in
pkgs.stdenvNoCC.mkDerivation {
  pname = "orrery-desktop";
  version = "1.0.0-${rev}";
  src = ../.;
  nativeBuildInputs = [ pkgs.esbuild ];
  installPhase = ''
    runHook preInstall
    mkdir -p "$out/lib" "$out/bin"
    esbuild desktop/main.ts desktop/preload.ts --bundle --platform=node --external:electron --outdir="$out/lib"
    printf '{"name":"orrery-desktop","productName":"Vada","version":"%s","main":"main.js"}\n' "$version" > "$out/lib/package.json"
    install -Dm644 desktop/orrery.svg "$out/share/icons/hicolor/scalable/apps/${id}.svg"
    install -Dm644 desktop/${id}.desktop "$out/share/applications/${id}.desktop"
    substituteInPlace "$out/share/applications/${id}.desktop" --replace-fail Exec=orrery-desktop "Exec=$out/bin/orrery-desktop"
    cat > "$out/bin/orrery-desktop" <<EOF_WRAPPER
    #!${pkgs.runtimeShell}
    if [[ "\$1" == --version ]]; then echo "vada-desktop $version"; exit 0; fi
    unset ELECTRON_RUN_AS_NODE ELECTRON_ENABLE_LOGGING NODE_OPTIONS
    exec ${pkgs.electron}/bin/electron --ozone-platform=wayland --wayland-app-id=${id} --class=${id} --name=${id} --disable-logging "$out/lib" "\$@"
    EOF_WRAPPER
    chmod +x "$out/bin/orrery-desktop"
    ln -s orrery-desktop "$out/bin/vada-desktop"
    runHook postInstall
  '';
  meta.mainProgram = "vada-desktop";
}
