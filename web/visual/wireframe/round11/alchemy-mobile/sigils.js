// Round 11, concept "alchemy". Two separate sets of drawings.
//   CODE:  a conversation's code. A planet or element: one glyph and one colour, on a glass seal.
//   PART:  the drawn vocabulary a work sigil is composed from. A sigil is a short list of parts with a place and a
//          size each ("crown@24,13,26 marks4@24,35,24"), so it depicts its subject and can be generated from content.
(() => {
  const A = (window.A = {});

  // ---- conversation codes. A code is a handle beside a conversation's true name: a glyph, a colour and a make.
  // Eight hues, each clear of the stage colours (peach, gold, white, pewter, verdigris), and two makes: glass (a
  // bead in the hue with a white glyph) and jet (a black bead with the glyph inlaid in the hue). Glyphs are planets,
  // elements, substances, the alchemical processes and the laboratory's own things (the forge, the furnace, the
  // crucible), chosen so no two share a silhouette and each has a name worth remembering. The order is the order
  // codes are given out; the first fourteen have fourteen different looks.
  const HUES = ['#f0384a', '#4fd65a', '#a95cff', '#4a6dff', '#c3e03c', '#ff62c6', '#4fb8ff', '#b0743f'];
  const [RED, GREEN, VIOLET, BLUE, LIME, PINK, SKY, BROWN] = HUES;
  const code = (name, hue, jet, g) => ({ name, hue, jet, g });
  A.CODE = {
    mars: code('Mars', RED, false, '<circle cx="10" cy="14.2" r="5.4"/><path d="M13.9 10.3L20 4.2M14.6 4h5.6v5.6"/>'),
    venus: code('Venus', GREEN, false, '<circle cx="12" cy="8.8" r="5"/><path d="M12 13.8V22M8.4 18h7.2"/>'),
    jupiter: code('Jupiter', VIOLET, false, '<path d="M5.5 8.2c.2-3.4 6-4.2 6 .3 0 3.2-2.6 5.6-5.8 7.3h13.2M15.6 4v17"/>'),
    saturn: code('Saturn', BLUE, false, '<path d="M9 3v13M5.6 6.8h6.8M9 11.2c1.6-2.2 6.4-2.6 6.4 1.6 0 2.6-2.6 3.2-2.6 5.6 0 1.4 1 2.2 2.4 2"/>'),
    sulphur: code('Sulphur', LIME, false, '<path d="M12 2.8l6 9H6zM12 11.8V22M8.4 17.6h7.2"/>'),
    fire: code('Fire', PINK, false, '<path d="M12 3.5L20.5 19h-17z"/>'),
    water: code('Water', SKY, false, '<path d="M12 20.5L3.5 5h17z"/>'),
    ceres: code('Ceres', BROWN, false, '<path d="M15.5 3.5a6 6 0 1 0 1 9.5M11 14v7.5M7.5 18h7"/>'),
    mercury: code('Mercury', SKY, true, '<circle cx="12" cy="11.5" r="4.2"/><path d="M12 15.7V22M9 19h6M7.3 3.2a4.7 4.7 0 0 0 9.4 0"/>'),
    neptune: code('Neptune', PINK, true, '<path d="M5 4c0 6 3 9 7 9s7-3 7-9M12 3v19M8.5 18h7"/>'),
    salt: code('Salt', LIME, true, '<circle cx="12" cy="12" r="8"/><path d="M4 12h16"/>'),
    vulcan: code('Vulcan', RED, true, '<path d="M4.5 5h11v5.5h-11zM15.5 7.5h4M10 10.5V21"/>'),
    calcination: code('Calcination', VIOLET, true, '<path d="M12 21V10M12 10c0-4-2-6.5-4.5-6.5S4 5.5 4 8M12 10c0-4 2-6.5 4.5-6.5S20 5.5 20 8"/>'),
    vitriol: code('Vitriol', GREEN, true, '<path d="M12 3c4 6 6.5 9 6.5 12.5a6.5 6.5 0 0 1-13 0C5.5 12 8 9 12 3z"/>'),
    fixation: code('Fixation', RED, false, '<path d="M5 4c4 2 10 2 14 0M5 20c4-2 10-2 14 0M9 5.5v13M15 5.5v13"/>'),
    dissolution: code('Dissolution', GREEN, false, '<circle cx="7" cy="10.5" r="2.6"/><circle cx="17" cy="13.5" r="2.6"/><path d="M4 8c2-4 9-5 15-2M20 16c-2 4-9 5-15 2"/>'),
    digestion: code('Digestion', VIOLET, false, '<circle cx="7" cy="15.5" r="2.8"/><path d="M9.6 14.4C8.5 9 9 4 13 4s5 4.5 4 9c-.6 3 .2 5.8 3 5"/>'),
    sublimation: code('Sublimation', BLUE, false, '<path d="M4 20h16M4 15.5h5a5.5 5.5 0 1 1 6 0h5"/>'),
    multiplication: code('Multiplication', LIME, false, '<path d="M3 9l3.5-3 3.5 3 3.5-3 3.5 3 3.5-3M3 17l3.5-3 3.5 3 3.5-3 3.5 3 3.5-3"/>'),
    projection: code('Projection', PINK, false, '<path d="M6 3c4 5 4 13 0 18M18 3c-4 5-4 13 0 18M4 12h16"/>'),
    aether: code('Aether', SKY, false, '<path d="M12 2.8l2.7 6 6.5.7-4.9 4.4 1.4 6.4-5.7-3.3-5.7 3.3 1.4-6.4-4.9-4.4 6.5-.7z"/>'),
    juno: code('Juno', BROWN, false, '<path d="M12 3v9M8 5.2l8 4.6M16 5.2l-8 4.6M12 12v9.5M8.5 17.5h7"/>'),
    crucible: code('Crucible', SKY, true, '<path d="M4.5 8h15l-2.5 12h-10zM9 4.5c1 1 1 2 0 3M13.5 3c1.4 1.4 1.4 3 0 4.5"/>'),
    retort: code('Retort', PINK, true, '<circle cx="9.5" cy="14.5" r="6"/><path d="M13.8 10.2L21 4.5v6"/>'),
    uranus: code('Uranus', LIME, true, '<path d="M6 3v9M18 3v9M6 7.5h12M12 7.5V14"/><circle cx="12" cy="18" r="3.6"/>'),
    chiron: code('Chiron', RED, true, '<circle cx="12" cy="17.5" r="4"/><path d="M12 13.5V3M12 8l5-5M12 8l5 4"/>'),
    vesta: code('Vesta', VIOLET, true, '<path d="M5 20h14M8 20l4-6 4 6M6.5 8l5.5 6 5.5-6M12 9V3"/>'),
    fermentation: code('Fermentation', GREEN, true, '<path d="M4 5l4 12 4-9c1 5 1 9 5 9a3.5 3.5 0 1 0-3.5-3.5c0 4-2 6-5 6"/>'),
    athanor: code('Athanor', BLUE, false, '<path d="M6 21V10.5L12 4l6 6.5V21zM9.5 21v-4a2.5 2.5 0 0 1 5 0v4M12 9.5v2.5"/>'),
    distillation: code('Distillation', BROWN, false, '<path d="M4 5v14M4 8c1-3 5-3 5 0v11M9 8c1-3 5-3 5 0v9c0 3 3 4 6 1M14 13c2-3 6-2 6 1s-3 5-6 6"/>'),
  };
  A.CODES = Object.keys(A.CODE);
  // A code is never given twice while its conversation, or that conversation's history, exists. When every glyph has
  // been given, the glyphs come round again in another hue, marked with the turn: "Mars II".
  const TURN = ['', 'II', 'III', 'IV', 'V', 'VI'];
  // A code may also carry a colour he chose when he started the conversation: "vitriol@3" is Vitriol in the fourth hue.
  A.HUES = HUES;
  A.code = id => {
    const [core, h] = id.split('@'), [base, n] = core.split('~'), c = A.CODE[base], turn = (n || 1) - 1;
    const k = turn ? { ...c, name: `${c.name} ${TURN[turn]}`, hue: HUES[(HUES.indexOf(c.hue) + 3 * turn) % HUES.length], turn } : c;
    return h === undefined ? k : { ...k, hue: HUES[+h] };
  };
  A.nextCode = used => {
    for (let turn = 1; ; turn++) { const k = A.CODES.map(c => (turn > 1 ? `${c}~${turn}` : c)).find(c => !used.has(c)); if (k) return k; }
  };

  // ---- the parts of a work sigil: 48-unit box, stroked; class f is a filled accent.
  A.PART = {
    flask: '<path d="M19 6h10M21 6v12.2a13.5 13.5 0 1 0 6 0V6"/>',
    tower: '<path d="M13 43V17h-3V8h5v4h5V8h8v4h5V8h5v9h-3v26z"/><path d="M20.5 43v-9a3.5 3.5 0 0 1 7 0v9M24 20v6"/>',
    towerO: '<path d="M13 43V17h-3V8h5v4h5V8h8v4h5V8h5v9h-3v26z"/>',
    doorway: '<path d="M11 43V21a13 13 0 0 1 26 0v22z"/>',
    sealbar: '<path d="M11 31h26"/><circle class="f" cx="24" cy="31" r="3.6"/>',
    gate: '<path d="M11 43V21a13 13 0 0 1 26 0v22z"/><path d="M17.5 12.5V43M24 8v35M30.5 12.5V43M11 25h26M11 34h26"/>',
    scroll: '<path d="M15 9h20v26a5 5 0 0 1-5 5H11a4 4 0 0 1-4-4h8V9"/><path d="M20.5 17h9.5M20.5 23h9.5M20.5 29h5.5"/>',
    scrollO: '<path d="M15 9h20v26a5 5 0 0 1-5 5H11a4 4 0 0 1-4-4h8V9"/>',
    tray: '<path d="M8 25l5-13h22l5 13v14H8z"/><path d="M8 25h10a6 6 0 0 0 12 0h10"/>',
    window: '<rect x="7" y="10" width="34" height="28" rx="2"/><path d="M7 17.5h34"/><circle class="f" cx="11.6" cy="13.8" r="1.3"/>',
    phone: '<rect x="14" y="5" width="20" height="38" rx="3.5"/><path d="M21 9.5h6"/>',
    balance: '<path d="M24 9v31M15 40h18M9 14h30"/><path d="M9 14L4.5 25a4.8 4.8 0 0 0 9 0zM39 14l-4.5 11a4.8 4.8 0 0 0 9 0z"/><circle cx="24" cy="6.8" r="2.2"/>',
    hourglass: '<path d="M13 6h22M13 42h22"/><path d="M15.5 6c0 10 8.5 11 8.5 18s-8.5 8-8.5 18M32.5 6c0 10-8.5 11-8.5 18s8.5 8 8.5 18"/><path class="f" d="M18.6 39c1-4.4 5.4-5 5.4-8 0 3 4.4 3.6 5.4 8z"/>',
    coin: '<circle cx="24" cy="24" r="16"/><circle cx="24" cy="24" r="11"/>',
    coins3: '<circle cx="24" cy="15" r="9"/><circle cx="14.5" cy="31" r="9"/><circle cx="33.5" cy="31" r="9"/>',
    eye: '<path d="M4 24c5.5-8 12.5-12 20-12s14.5 4 20 12c-5.5 8-12.5 12-20 12S9.5 32 4 24z"/><circle cx="24" cy="24" r="6.5"/><circle class="f" cx="24" cy="24" r="2.6"/>',
    ouroboros: '<path d="M37.6 17.6A15 15 0 1 0 39 24"/><path d="M39 24.6l-5.2-4.4M39 24.6l4.4-5.2"/>',
    ladder: '<path d="M16 5v38M32 5v38M16 12h16M16 20h16M16 28h16M16 36h16"/>',
    anchor: '<circle cx="24" cy="8.5" r="3.5"/><path d="M24 12v30M16 19h16M10 29c0 8 6 13 14 13s14-5 14-13"/>',
    bell: '<path d="M24 5v4M11 35c4-3 4-8 4-14a9 9 0 0 1 18 0c0 6 0 11 4 14z"/><path d="M20 39.5a4 4 0 0 0 8 0"/>',
    furnace: '<path d="M12 43V22a12 12 0 0 1 24 0v21z"/><path d="M8 43h32M24 10V5M20 5h8M18 43v-7a6 6 0 0 1 12 0v7"/><path class="f" d="M24 30.5c1.6 2.4 3 3.4 3 5.8a3 3 0 0 1-6 0c0-1.4 1-2 1.5-3 .5 1 1 1 1 1 .2-1.4.2-2.4.5-3.8z"/>',
    urn: '<path d="M17 13h14l3.5 5v19a5 5 0 0 1-5 5h-11a5 5 0 0 1-5-5V18z"/><path d="M13.5 18h21M20 8h8v5h-8z"/>',
    helm: '<path d="M11 42V23a13 13 0 0 1 26 0v19z"/><path d="M11 27h17v6H11M28 27v15M24 10V4"/>',
    shield: '<path d="M24 5l15 5v12c0 10-6.5 16.5-15 21-8.5-4.5-15-11-15-21V10z"/>',
    compass: '<circle cx="24" cy="8" r="3"/><path d="M22.8 10.8L13 42M25.2 10.8L35 42M17 31h14"/>',
    book: '<path d="M24 13v28M24 13c-3-3-9-4-16-4v28c7 0 13 1 16 4 3-3 9-4 16-4V9c-7 0-13 1-16 4z"/>',
    banner: '<path d="M6 15c6-5 12 5 18 0s12-5 18 0v17c-6-5-12 5-18 0s-12-5-18 0z"/>',
    tree: '<path d="M24 44V24M24 32l-10-9M24 28l10-9M24 24V10.5"/><circle cx="24" cy="7.5" r="3"/><circle cx="12" cy="20.6" r="3"/><circle cx="36" cy="16.6" r="3"/>',
    dial: '<path d="M6 34a18 18 0 0 1 36 0z"/><path d="M24 34l9-11M24 16v3M11.5 21.5l2 2M36.5 21.5l-2 2"/><circle class="f" cx="24" cy="34" r="2.4"/>',
    link: '<circle cx="17.5" cy="24" r="9.5"/><circle cx="30.5" cy="24" r="9.5"/>',
    spark: '<path d="M24 5l4.2 14.8L43 24l-14.8 4.2L24 43l-4.2-14.8L5 24l14.8-4.2z"/>',
    crown: '<path d="M8 36L6 15l9.5 9L24 11l8.5 13L42 15l-2 21z"/><path d="M8 41h32"/>',
    key: '<circle cx="16" cy="16" r="8"/><path d="M21.7 21.7L41 41M33 33l5-5M38 38l4-4"/>',
    lens: '<circle cx="20.5" cy="20.5" r="12.5"/><path d="M29.5 29.5L43 43"/>',
    pin: '<path d="M24 45V29M14 29h20l-4-8V9H18v12zM16 9h16"/>',
    moon: '<path d="M31 6a18.5 18.5 0 1 0 0 36A15 15 0 0 1 31 6z"/>',
    wave: '<path d="M4 24c5-7 9 7 14 0s8 7 13 0 9 5 13 0"/>',
    quill: '<path d="M41 6C25 8 14 20 11 39l5-9c10-1 19-8 25-24zM11 39l-4 4"/>',
    flag: '<path d="M12 44V6M12 8h24l-6 8 6 8H12"/>',
    arch: '<path d="M6 42V26a18 18 0 0 1 36 0v16M15 42V27a9 9 0 0 1 18 0v15"/>',
    tag: '<path d="M6 24L24 6h18v18L24 42z"/><circle cx="33" cy="15" r="3"/>',
    arrowUp: '<path d="M24 42V8M11 21L24 7l13 14"/>',
    arrowDown: '<path d="M24 6v34M11 27l13 14 13-14"/>',
    arrowR: '<path d="M6 24h34M27 11l14 13-14 13"/>',
    arrowsLR: '<path d="M6 16h34M31 8l9 8-9 8M42 33H8M17 25l-9 8 9 8"/>',
    marks4: '<path d="M9 42V26M19 42V10M29 42V20M39 42V32"/>',
    dots3: '<circle class="f" cx="9" cy="24" r="4.4"/><circle class="f" cx="24" cy="24" r="4.4"/><circle class="f" cx="39" cy="24" r="4.4"/>',
    cross: '<path d="M10 10l28 28M38 10L10 38"/>',
    bars2: '<path d="M17 10v28M31 10v28"/>',
    delta: '<path d="M24 8l17 31H7z"/>',
    one: '<path d="M24 8v32M16.5 15L24 8"/>',
    drop: '<path d="M24 5c7 10 12 16 12 23a12 12 0 0 1-24 0c0-7 5-13 12-23z"/>',
  };

  // The keywords a sigil can be generated from, in order: the first that matches a title gives the body, the next
  // different one gives the mark above it. In the product a model chooses the parts when it drafts the contract;
  // this list is the wireframe's stand-in for that choice.
  const KEYS = [
    ['android|phone', 'phone'], ['web client|web inbox|the web|page', 'window'], ['inbox', 'tray'], ['host|machine|controller|ultraviolet', 'tower'],
    ['gateway', 'arch'], ['ledger', 'book'], ['account|spent|llm', 'coin'], ['limit', 'dial'], ['release|releases', 'tag'], ['gambit', 'helm'],
    ['steelman', 'shield'], ['planner', 'compass'], ['evidence', 'lens'], ['review|judg', 'eye'], ['wait', 'hourglass'], ['stall|notice|tell', 'bell'],
    ['branch|task', 'tree'], ['conversation|pane|transcript|prompt', 'banner'], ['steer|amend', 'quill'], ['record|contract|design', 'scroll'],
    ['sync|retr|replan|recover', 'ouroboros'], ['question|escalat', 'ladder'], ['base|main|start', 'flag'], ['tool', 'key'], ['epic', 'flask'], ['engine', 'furnace'],
  ];
  A.sigilFor = title => {
    const t = title.toLowerCase(), hit = [];
    for (const [re, part] of KEYS) if (new RegExp(re).test(t) && !hit.includes(part)) hit.push(part);
    if (!hit.length) return 'flask@24,24,44';
    return hit.length === 1 ? `${hit[0]}@24,24,44` : `${hit[0]}@24,29,36 ${hit[1]}@39,9,17`;
  };

  // A sigil as SVG content in a 48-unit box. Strokes are given in screen pixels: w is the stroke at the drawn size.
  A.sigil = spec => spec.split(' ').map(p => {
    const [name, at] = p.split('@'), [cx, cy, s] = at.split(',').map(Number), k = s / 48;
    return `<g transform="translate(${cx - s / 2} ${cy - s / 2}) scale(${k})" style="stroke-width:calc(var(--w) * ${(1 / k).toFixed(3)}px)">${A.PART[name]}</g>`;
  }).join('');
  // A sigil inside a group centred on 0,0 (for the field), and as a stand-alone picture (for a card or a row).
  A.sigilG = (spec, size, w) => `<g class="sgk" transform="translate(${-size / 2} ${-size / 2}) scale(${size / 48})" style="--w:${((w * 48) / size).toFixed(2)}">${A.sigil(spec)}</g>`;
  A.sigilSVG = (spec, size) => `<svg class="sg" width="${size}" height="${size}" viewBox="0 0 48 48" style="--w:${((Math.max(1.3, Math.min(2.4, size / 20)) * 48) / size).toFixed(2)}"><g class="sgk">${A.sigil(spec)}</g></svg>`;

  // A conversation's seal: a bead with its glyph, in glass or in jet. sealG is centred on 0,0 at radius 23.
  A.sealG = id => {
    const c = A.code(id);
    return `<circle class="sock" r="23"/><circle class="orb" r="19" fill="url(#${c.jet ? 'orb-jet' : 'orb-' + HUES.indexOf(c.hue)})"/>${c.jet ? '<circle class="inlay" r="16.4"/>' : ''}<ellipse class="shine" cx="-5.5" cy="-9" rx="8.4" ry="4.8" transform="rotate(-28 -5.5 -9)"/><g class="gl${c.jet ? ' jet' : ''}" transform="translate(-13 -13) scale(1.083)">${c.g}</g>${c.turn ? `<text class="turn" y="21.5">${TURN[c.turn]}</text>` : ''}`;
  };
  A.sealSVG = (id, size) => `<svg class="seal" width="${size}" height="${size}" viewBox="-24 -24 48 48" style="--h:${A.code(id).hue}">${A.sealG(id)}</svg>`;
  const glow = (id, hue, a) => `<radialGradient id="glow-${id}"><stop offset="0" stop-color="${hue}" stop-opacity="${a}"/><stop offset=".55" stop-color="${hue}" stop-opacity="${a / 3}"/><stop offset="1" stop-color="${hue}" stop-opacity="0"/></radialGradient>`;
  A.defs = () => `<svg width="0" height="0" style="position:absolute"><defs>
    <radialGradient id="mark-ground" cx="38%" cy="30%" r="80%"><stop offset="0" stop-color="#dcc1fb"/><stop offset=".6" stop-color="#b48fe6"/><stop offset="1" stop-color="#7b5cb0"/></radialGradient>
    <radialGradient id="orb-jet" cx="36%" cy="28%" r="78%"><stop offset="0" stop-color="#4a4f63"/><stop offset=".45" stop-color="#171922"/><stop offset="1" stop-color="#06070b"/></radialGradient>
    ${glow('quick', '#eaf0ff', 0.55)}${glow('wait', '#fab387', 0.8)}${glow('gold', '#ffe9a8', 0.9)}
    ${HUES.map((h, i) => `<radialGradient id="orb-${i}" cx="36%" cy="28%" r="78%"><stop offset="0" stop-color="color-mix(in srgb, ${h} 84%, #fff)"/><stop offset=".5" stop-color="${h}"/><stop offset="1" stop-color="color-mix(in srgb, ${h} 32%, #05070b)"/></radialGradient>`).join('')}
  </defs></svg>`;

  // Orrery's own mark, from the app's launcher icon (android/app/src/main/res/drawable/ic_launcher_foreground.xml).
  A.MARK = '<path fill="#11111b" fill-rule="evenodd" d="M30.61,57.14 30.55,56.99 30.49,56.9 30.37,56.8 30.22,56.74 30.12,56.72 29.96,56.73 29.85,56.76 29.72,56.84 28.68,57.76 27.83,58.6 27.45,59.01 26.94,59.61 26.34,60.41 25.97,60.98 25.6,61.7 25.39,62.25 25.25,62.76 25.18,63.25 25.18,63.54 25.2,63.84 25.29,64.28 25.46,64.71 31.38,62.55 31.08,62.42 30.89,62.32 30.71,62.19 30.56,62.06 30.44,61.92 30.34,61.77 30.25,61.55 30.22,61.38 30.21,61.2 30.22,61.01 30.34,60.6 30.54,60.17 30.94,59.57 30.99,59.37 30.98,59.21 30.74,58ZM82.75,43.86 82.6,43.42 82.39,43.03 82.11,42.66 81.77,42.32 81.36,42.01 80.88,41.73 80.34,41.48 79.73,41.26 78.83,41.01 77.83,40.81 77,40.7 75.81,40.61 74.87,40.58 74.32,40.58 74.17,40.63 74.05,40.73 73.95,40.85 73.91,40.95 73.88,41.16 73.94,41.36 74.52,42.34 74.98,43.19 75.07,43.32 75.25,43.44 75.93,43.65 76.38,43.85 76.72,44.09 76.85,44.22 77,44.43 77.07,44.58 77.12,44.75 77.14,44.92 77.14,45.12 77.05,45.51 76.97,45.72 76.83,46.01Z"/>'
    + '<path fill="#1e1e2e" fill-rule="evenodd" d="M40.76,69.44 40.65,69.47 40.55,69.54 40.44,69.71 40.42,69.82 40.44,69.94 40.54,70.11 41.08,70.56 41.9,71.17 42.76,71.74 43.21,72.01 44.1,72.52 44.56,72.76 45.49,73.2 46.44,73.59 46.93,73.77 47.91,74.1 48.89,74.37 49.4,74.49 49.91,74.6 50.91,74.77 51.43,74.84 52.45,74.94 52.97,74.97 54,75 54.52,74.99 55.54,74.94 56.58,74.84 57.59,74.69 58.1,74.6 59.1,74.37 59.61,74.24 60.1,74.09 61.07,73.77 61.56,73.59 62.51,73.2 63.45,72.76 63.9,72.52 64.79,72.01 65.24,71.74 66.09,71.17 66.92,70.55 67.71,69.9 68.11,69.56 68.85,68.85 69.21,68.48 69.56,68.1 70.23,67.33 70.87,66.51 71.46,65.67 71.74,65.23 72.27,64.36 72.52,63.9 72.76,63.44 73.2,62.51 73.59,61.55 73.94,60.59 74.1,60.09 74.37,59.11 74.49,58.6 74.66,57.73 74.65,57.54 74.57,57.4 74.45,57.3 74.25,57.26 74.1,57.3 72.28,58.37 70.25,59.49 68.12,60.57 65.93,61.62 64.1,62.45 61.77,63.43 59.4,64.37 57,65.25 54.59,66.06 52.66,66.67 50.72,67.24 48.81,67.76 46.47,68.34 44.62,68.74 42.79,69.1ZM33.89,60.06 33.94,60.17 34.02,60.26 34.12,60.32 34.24,60.35 35.11,60.33 36.23,60.26 37.5,60.12 38.88,59.91 40.37,59.65 41.95,59.33 43.62,58.95 45,58.6 46.78,58.12 48.24,57.7 49.71,57.25 51.58,56.64 54.58,55.6 57.55,54.47 59.37,53.73 60.79,53.13 62.18,52.51 63.85,51.74 65.13,51.11 66.65,50.34 67.8,49.72 69.13,48.96 70.35,48.22 71.43,47.51 72.38,46.83 73.19,46.19 73.27,46.1 73.32,45.99 73.33,45.88 73.31,45.76 72.98,45.02 72.52,44.1 72.01,43.2 71.46,42.33 70.86,41.49 70.23,40.67 69.56,39.89 68.85,39.15 68.11,38.44 67.33,37.77 66.51,37.14 65.67,36.54 64.8,35.99 63.9,35.48 62.98,35.02 62.51,34.8 61.55,34.41 60.58,34.06 59.6,33.76 58.6,33.51 57.59,33.31 56.57,33.16 55.54,33.06 54.52,33.01 53.49,33.01 52.46,33.06 51.43,33.16 50.41,33.31 49.9,33.4 48.89,33.63 47.9,33.91 46.92,34.23 45.96,34.6 45.03,35.01 44.11,35.48 43.21,35.99 42.34,36.54 41.49,37.13 40.68,37.76 40.28,38.1 39.52,38.79 38.79,39.52 38.1,40.28 37.45,41.08 36.83,41.9 36.26,42.76 35.73,43.64 35.24,44.55 34.8,45.49 34.41,46.44 34.23,46.93 33.9,47.91 33.63,48.9 33.4,49.91 33.23,50.92 33.1,51.95 33.03,52.97 33,54 33.03,55.03 33.1,56.05 33.23,57.08 33.4,58.09 33.63,59.1ZM63.72,48.54 63.76,48.77 63.7,49 63.6,49.16 63.41,49.3 55.85,52.05 55.66,52.09 55.49,52.07 55.33,52 55.19,51.89 55.1,51.76 54.12,49.07 54.08,48.88 54.1,48.7 54.19,48.51 54.31,48.38 54.47,48.29 61.99,45.56 62.18,45.52 62.35,45.54 62.5,45.6 62.63,45.71 62.74,45.85ZM39.98,46.08 39.65,45.86 39.49,45.72 39.25,45.44 39.06,45.09 38.98,44.89 38.9,44.51 38.9,44.11 38.97,43.75 39.04,43.54 39.22,43.2 39.46,42.91 39.61,42.76 39.94,42.54 40.28,42.39 40.49,42.34 40.88,42.3 41.27,42.33 41.64,42.44 48.87,45.35 49.21,45.52 49.38,45.65 49.66,45.93 49.87,46.24 50.03,46.62 50.11,47.01 50.12,47.2 50.08,47.58 49.96,47.97 46.21,55.02 46.11,55.19 45.87,55.48 45.71,55.62 45.4,55.83 45.02,55.99 44.65,56.06 44.44,56.07 44.07,56.03 43.88,55.99 43.5,55.83 43.33,55.73 43.04,55.49 42.78,55.17 42.68,55.01 42.54,54.66 42.49,54.45 42.45,54.08 42.49,53.67 42.6,53.3 45.09,48.62 45.14,48.43 45.09,48.24 44.99,48.12 44.89,48.06Z"/>'
    + '<path fill="#94e2d5" fill-rule="evenodd" d="M45.3,48.23 42.68,53.13 42.53,53.49 42.46,53.88 42.46,54.27 42.53,54.65 42.68,55.01 42.9,55.34 43.18,55.62 43.51,55.84 43.87,55.99 44.25,56.06 44.64,56.06 44.84,56.03 45.03,55.99 45.39,55.83 45.72,55.62 45.86,55.49 46.11,55.18 49.97,47.97 50.03,47.78 50.11,47.39 50.11,47 50.03,46.61 49.88,46.25 49.66,45.92 49.37,45.64 49.04,45.43 41.64,42.44 41.45,42.38 41.07,42.31 40.87,42.3 40.48,42.34 40.11,42.46 39.93,42.54 39.76,42.65 39.46,42.9 39.22,43.21 39.04,43.55 38.93,43.93 38.89,44.32 38.93,44.71 39.05,45.08 39.24,45.43 39.49,45.73 39.8,45.97 40.15,46.15Z"/>'
    + '<path fill="#f9e2af" fill-rule="evenodd" d="M62.76,45.92 62.64,45.72 62.51,45.6 62.28,45.53 62.05,45.54 54.48,48.29 54.32,48.38 54.2,48.5 54.12,48.66 54.08,48.83 54.1,49.01 55.08,51.69 55.16,51.85 55.28,51.97 55.5,52.07 55.67,52.09 55.84,52.05 63.36,49.32 63.52,49.23 63.64,49.11 63.72,48.95 63.76,48.78 63.74,48.6Z"/>'
    + '<path fill="#11111b" fill-rule="evenodd" d="M25.34,64.43 25.53,64.85 25.79,65.22 26.11,65.57 26.5,65.89 26.95,66.18 27.47,66.44 28.06,66.67 28.7,66.88 29.41,67.05 30.18,67.19 31,67.3 31.88,67.37 32.82,67.42 33.8,67.43 34.83,67.41 35.91,67.36 37.04,67.27 38.2,67.16 39.4,67.01 40.64,66.83 41.91,66.62 43.21,66.38 45.88,65.81 48.63,65.12 51.43,64.33 54.26,63.44 57.08,62.46 59.87,61.39 62.61,60.26 65.26,59.07 67.81,57.82 70.22,56.54 71.37,55.89 72.48,55.24 73.54,54.58 74.56,53.92 75.53,53.26 76.44,52.61 77.3,51.95 78.11,51.3 78.85,50.66 79.54,50.03 80.16,49.4 80.72,48.79 81.22,48.19 81.65,47.6 82.02,47.03 82.32,46.48 82.55,45.94 82.71,45.43 82.8,44.93 82.82,44.46 82.78,44.01 82.66,43.57 77.01,45.62 76.81,46.04 76.59,46.39 76.31,46.75 75.98,47.13 75.6,47.52 75.16,47.92 74.13,48.77 72.9,49.65 71.49,50.57 69.91,51.52 68.17,52.48 66.93,53.12 65.3,53.93 63.95,54.57 62.19,55.36 60.74,55.98 58.89,56.74 57.38,57.33 55.47,58.04 53.94,58.59 52.02,59.24 50.49,59.73 48.6,60.3 47.11,60.72 45.3,61.21 43.88,61.56 42.17,61.94 40.22,62.32 38.4,62.62 36.73,62.82 35.22,62.93 33.88,62.94 33.29,62.92 32.74,62.86 32.25,62.79 31.8,62.69 31.41,62.57 30.99,62.38Z"/>';
  // The mark on its mauve ground, as the launcher draws it: a round medallion, centred on 0,0, radius r.
  A.markG = r => `<circle r="${r}" fill="url(#mark-ground)"/><g transform="scale(${(r * 2) / 62}) translate(-54 -54)">${A.MARK}</g>`;

  // The few interface icons: 24-unit box, stroked.
  const UI = {
    left: '<path d="M14.5 6l-6 6 6 6"/>', right: '<path d="M9.5 6l6 6-6 6"/>', down: '<path d="M6 9.5l6 6 6-6"/>',
    close: '<path d="M6 6l12 12M18 6L6 18"/>', plus: '<path d="M12 5v14M5 12h14"/>', send: '<path d="M12 19V5M6 11l6-6 6 6"/>',
    knot: '<circle cx="12" cy="12" r="4"/><path d="M3 12h5M16 12h5"/>', play: '<path d="M8 5.5v13l11-6.5z"/>',
    dice: '<rect x="4.5" y="4.5" width="15" height="15" rx="3"/><circle cx="9" cy="9" r=".6"/><circle cx="15" cy="15" r=".6"/><circle cx="12" cy="12" r=".6"/>',
    find: '<circle cx="10.5" cy="10.5" r="6"/><path d="M15 15l5.5 5.5"/>', undo: '<path d="M8 5L4 9l4 4M4 9h10a5.5 5.5 0 0 1 0 11H9"/>',
    move: '<path d="M12 3v18M3 12h18M9 6l3-3 3 3M9 18l3 3 3-3M6 9l-3 3 3 3M18 9l3 3-3 3"/>', check: '<path d="M5 12.5l4.5 4.5L19 7.5"/>',
    // the conversation's own: who speaks, the kinds of tool, a machine, a pin, more
    person: '<circle cx="12" cy="8" r="3.5"/><path d="M5 20c0-4 3-6.5 7-6.5s7 2.5 7 6.5"/>', phone: '<rect x="7" y="3" width="10" height="18" rx="2.2"/><path d="M11 17.5h2"/>', shell: '<rect x="3" y="4.5" width="18" height="15" rx="2.5"/><path d="M7 10l3 2.5-3 2.5M12.5 15h4.5"/>',
    doc: '<path d="M7 3.5h7l4 4V20.5H7zM14 3.5v4h4M10 12h5M10 16h5"/>', edit: '<path d="M4 20l1-4L16 5l3 3L8 19zM14 7l3 3"/>',
    agent: '<circle cx="6" cy="12" r="2.5"/><circle cx="18" cy="6" r="2.5"/><circle cx="18" cy="18" r="2.5"/><path d="M8.5 12h3.5M12 12c0-4 1.5-6 3.5-6M12 12c0 4 1.5 6 3.5 6"/>',
    gear: '<circle cx="12" cy="12" r="3.2"/><path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M18.4 5.6l-2.1 2.1M7.7 16.3l-2.1 2.1"/>',
    server: '<rect x="4" y="4.5" width="16" height="6" rx="1.5"/><rect x="4" y="13.5" width="16" height="6" rx="1.5"/><path d="M7.5 7.5h.01M7.5 16.5h.01"/>',
    pin: '<path d="M9 4h6l-1 6 3 3H7l3-3zM12 13v7"/>', link: '<path d="M10.5 13.5a3.8 3.8 0 0 0 5.4 0l3-3a3.8 3.8 0 0 0-5.4-5.4l-1.2 1.2M13.5 10.5a3.8 3.8 0 0 0-5.4 0l-3 3a3.8 3.8 0 0 0 5.4 5.4l1.2-1.2"/>', more: '<path d="M5.5 12h.01M12 12h.01M18.5 12h.01"/>', think: '<path d="M9.5 6l6 6-6 6"/>',
  };
  A.ui = (name, size = 16, sw = 2) => `<svg class="ic" width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${sw}" stroke-linecap="round" stroke-linejoin="round">${UI[name]}</svg>`;
})();
