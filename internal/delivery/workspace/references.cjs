// A virtual source tree. Only the installed compiler and stdin enter the program.
const ts = require(process.argv[1])
const files = new Map()
for (const [path, text] of Object.entries(JSON.parse(require("fs").readFileSync(0, "utf8")))) {
  const name = "/" + path
  files.set(name, ts.createSourceFile(name, text, ts.ScriptTarget.Latest, true))
}
const options = {
  noLib: true, allowJs: true, checkJs: true, types: [],
  module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler,
  moduleDetection: ts.ModuleDetectionKind.Force, jsx: ts.JsxEmit.Preserve
}
const host = {
  getSourceFile: name => files.get(name),
  getDefaultLibFileName: () => "",
  getCurrentDirectory: () => "/",
  getCanonicalFileName: name => name,
  useCaseSensitiveFileNames: () => true,
  getNewLine: () => "\n",
  fileExists: name => files.has(name),
  readFile: name => files.get(name)?.text,
  writeFile: () => {}
}
const program = ts.createProgram([...files.keys()], options, host)
const checker = program.getTypeChecker()
const result = Object.create(null)
const offsets = new Map()
for (const file of files.values()) {
  const pos = new Uint32Array(file.text.length + 1)
  let i = 0, b = 0
  for (const ch of file.text) {
    pos[i] = b
    b += Buffer.byteLength(ch)
    i += ch.length
  }
  pos[i] = b
  offsets.set(file, pos)
}
for (const file of files.values()) {
  const pos = offsets.get(file)
  const out = result[file.fileName.slice(1)] = {
    declarations: file.statements.map(d => [pos[d.getStart(file)], pos[d.end]]),
    uses: [], missing: program.getSyntacticDiagnostics(file).length > 0
  }
  function visit(n) {
    if (ts.isIdentifier(n)) {
      let symbol = checker.getSymbolAtLocation(n)
      if (symbol && (symbol.flags & ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol)
      if (!symbol?.declarations?.length) out.missing = true
      for (const decl of symbol?.declarations || []) {
        const target = decl.getSourceFile()
        if (decl.name === n || !offsets.has(target)) continue
        out.uses.push({use: pos[n.getStart(file)], def: offsets.get(target)[decl.getStart(target)],
          file: target.fileName.slice(1), name: n.text})
      }
    }
    ts.forEachChild(n, visit)
  }
  visit(file)
}
process.stdout.write(JSON.stringify(result))
