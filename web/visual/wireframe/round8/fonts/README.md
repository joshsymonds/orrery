# Fonts for the round 8 wireframe

`inter.woff` and `inter-Italic.woff` are Inter 4.1 (the variable fonts, weights 100 to 900), subset to Latin with
`pyftsubset` from the `inter` package of the flake's nixpkgs. Inter is licensed under the SIL Open Font License 1.1;
the licence and copyright strings are kept in each file's name table.

They are here so the drawings show the owner's 2026-11-21 type decision (Inter for reading text, Orrery Mono for
machine text) on any machine. The clients get their own copies with the token change (BACKLOG, T1).

    nix shell --inputs-from . nixpkgs#python3Packages.fonttools -c pyftsubset \
      "$(nix build --no-link --print-out-paths --inputs-from . nixpkgs#inter)/share/fonts/truetype/InterVariable.ttf" \
      --output-file=inter.woff --flavor=woff --name-IDs='*' --layout-features='kern,liga,calt,tnum,case' \
      --unicodes='U+0020-007E,U+00A0-00FF,U+2010-2027,U+2030-203A,U+2190-2193,U+2212,U+00D7'
