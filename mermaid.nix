# Both clients use the same standalone browser build, including its diagram types.
# Nothing is fetched when viewing a conversation.
pkgs:
let
  src = pkgs.fetchurl {
    url = "https://registry.npmjs.org/mermaid/-/mermaid-12.4.1.tgz";
    hash = "sha256-RRUApz8/JPbJc7pIndEs3vo5NRHRTDQlA3tboCKjTdY=";
  };
in
pkgs.runCommand "orrery-mermaid" { } ''
  tar -xzf ${src} package/dist/mermaid.min.js package/LICENSE
  mkdir "$out"
  cp package/dist/mermaid.min.js "$out/"
  cp package/LICENSE "$out/mermaid-LICENSE.txt"
''
