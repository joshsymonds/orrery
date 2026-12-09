import type { JSX } from "preact";

import type { RegionShape, RegionShape_Outline, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { regionStyle, stateClass, stateParts, stateWords, tabsOf } from "./marks";
import type { DrawnRegion } from "./model";

// The attributes an outline's element is drawn with: the record gives only these, and any other it carries is not drawn.
const shapeAttributes = ["cx", "cy", "rx", "ry", "r", "d"] as const;

// Shape is an outline's element's attributes, each of the allowed ones it has.
type Shape = Partial<Record<(typeof shapeAttributes)[number], string>>;

// anchorShift gives how far a label is moved to stand on its anchor: it starts at its point, is centred on it, or ends at it.
const anchorShift: Readonly<Record<string, string>> = { start: "0%", middle: "-50%", end: "-100%" };

// world draws a world: each region is one shape on a figure, built from the record's outlines. An outline stands until a part
// makes it, and is then filled in that part's colour. Each shape has its name and one line beside it, on the leader its outline
// draws. The figure is an SVG built element by element from the allowed attributes; no markup is parsed from the record.
export function world(sheet: Sheet, regions: DrawnRegion[]): JSX.Element {
  return (
    <div class="bp-world" style={`width:${sheet.width}px;height:${sheet.height}px`}>
      <svg
        class="bp-world-figure"
        width={sheet.width}
        height={sheet.height}
        viewBox={`0 0 ${sheet.width} ${sheet.height}`}
        aria-hidden="true"
      >
        <defs>
          <pattern
            id="bp-world-hatch"
            class="bp-world-hatch"
            width="9"
            height="9"
            patternUnits="userSpaceOnUse"
            patternTransform="rotate(45)"
          >
            <path d="M0 0V9" />
          </pattern>
        </defs>
        {regions.map((drawn) => drawShape(drawn))}
      </svg>
      {regions.map((drawn) => drawLabel(drawn))}
    </div>
  );
}

// shapeOf gives a region's shape, which a world's region must have.
function shapeOf(drawn: DrawnRegion): RegionShape {
  const shape = drawn.region.shape;
  if (shape === undefined) {
    throw new Error(`world: region ${drawn.key} has no shape to draw`);
  }
  return shape;
}

// drawShape draws one region's outlines, in the order the record gives them, in the look its state wears.
function drawShape(drawn: DrawnRegion): JSX.Element {
  const { state } = drawn;
  return (
    <g
      class={`bp-world-shape ${stateClass(state)}`}
      data-key={drawn.key}
      data-state={state.kind}
      data-parts={stateParts(state)
        .map((part) => part.number)
        .join(" ")}
      style={regionStyle(state)}
    >
      {shapeOf(drawn).outlines.map((outline) => outlineOf(drawn.key, outline))}
    </g>
  );
}

// outlineOf draws one outline as the element it names, with the allowed attributes it carries. An element a world does not draw
// is refused, not drawn.
function outlineOf(key: string, outline: RegionShape_Outline): JSX.Element {
  const attrs = allowedAttributes(outline.attributes);
  const cls = `bp-outline bp-outline-${outline.style === "" ? "plain" : outline.style}`;
  switch (outline.element) {
    case "ellipse":
      return <ellipse class={cls} {...attrs} />;
    case "circle":
      return <circle class={cls} {...attrs} />;
    case "path":
      return <path class={cls} {...attrs} />;
    default:
      throw new Error(`world: region ${key} has an outline that is a ${outline.element}, which a world does not draw`);
  }
}

// allowedAttributes gives the attributes of an outline that a world draws: those of shapeAttributes, and no other.
function allowedAttributes(attributes: Readonly<Record<string, string>>): Shape {
  const allowed: Shape = {};
  for (const name of shapeAttributes) {
    if (Object.hasOwn(attributes, name)) {
      allowed[name] = attributes[name];
    }
  }
  return allowed;
}

// drawLabel draws a region's name and its line beside its shape, at its label's point, with the part's tab and what its state
// writes, in the look its state wears.
function drawLabel(drawn: DrawnRegion): JSX.Element {
  const shape = shapeOf(drawn);
  const at = shape.label;
  if (at === undefined) {
    throw new Error(`world: region ${drawn.key} has no label to stand beside its shape`);
  }
  if (!Object.hasOwn(anchorShift, shape.anchor)) {
    throw new Error(`world: region ${drawn.key} has the anchor ${shape.anchor}, which a label does not stand on`);
  }
  return (
    <div
      class={`bp-world-label ${stateClass(drawn.state)}`}
      data-label={drawn.key}
      style={`left:${at.x}px;top:${at.y}px;transform:translateX(${anchorShift[shape.anchor]})`}
    >
      {tabsOf(drawn.state)}
      <b class="bp-world-name">{shape.name}</b>
      <span class="bp-world-line">{shape.line}</span>
      {stateWords(drawn.state)}
    </div>
  );
}
