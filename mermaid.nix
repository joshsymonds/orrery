# Browser and Android both render locally. Embed the font data in the CSS so
# opaque-origin frames and offline WebViews never have to request font URLs.
pkgs:
let
  src = pkgs.fetchurl {
    url = "https://registry.npmjs.org/mermaid/-/mermaid-12.4.1.tgz";
    hash = "sha256-RRUApz8/JPbJc7pIndEs3vo5NRHRTDQlA3tboCKjTdY=";
  };
  katex = pkgs.fetchurl {
    url = "https://registry.npmjs.org/katex/-/katex-0.16.22.tgz";
    hash = "sha256-6eDRZ9sxdUgcutr/OOjZCxMPaj3bRRpH5DxXf9UR82U=";
  };
in
pkgs.runCommand "orrery-mermaid" { } ''
  tar -xzf ${src} package/dist/mermaid.min.js package/LICENSE
  mkdir "$out"
  cp package/dist/mermaid.min.js "$out/"
  cp package/LICENSE "$out/mermaid-LICENSE.txt"
  tar -xzf ${katex} package/dist/katex.min.js package/dist/katex.min.css package/dist/fonts package/LICENSE
  cp package/dist/katex.min.js "$out/"
  cp package/LICENSE "$out/katex-LICENSE.txt"
  cd package/dist
  ${pkgs.python3}/bin/python - > "$out/katex.min.css" <<'PY'
import base64, pathlib, re
def embed(match):
    data = base64.b64encode(pathlib.Path(match[1]).read_bytes()).decode()
    return 'src:url(data:font/woff2;base64,' + data + ') format("woff2")'
print(re.sub(r'src:url\((fonts/[^)]+\.woff2)\)[^}]+', embed, pathlib.Path("katex.min.css").read_text()))
PY
''
