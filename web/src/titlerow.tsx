import { type ComponentChildren, Fragment, type JSX } from "preact";

import { StateGlyph } from "./glyphs";

// A crumb's label is text, or the title a row's conversation head draws (TitleParts).
export interface Crumb {
  label: ComponentChildren;
  onGo?: () => void;
  place?: boolean;
  // host, on a place crumb, is the host the directory is on; the phone layout names it after the directory.
  host?: string;
}

// crumbClass is the class of a crumb: "crumb", plus "here" for the page, and "place" and the inbox's "project-name" for the
// project, so its name reads as the inbox's project head draws it.
function crumbClass(here: string, place: boolean | undefined): string {
  return ["crumb", here, place ? "place project-name" : ""].filter(Boolean).join(" ");
}

// TitleRow is the title row every page shares, as round 6 draws it: one line holding the back button, when it is given, the
// breadcrumb, the state, and the commands the children are, pushed to its end. The line never wraps: the
// page's crumb is cut short to keep the commands in view, and carries its whole text as its title when it is text. A ›
// stands between crumbs. Back, when given, and every crumb but the last call their handlers; a crumb with no handler is a
// plain label, and the last crumb is the page itself, a span marked as the current page. A place crumb, a project, draws
// as the inbox draws a project's name. Every text is a
// child text node, so markup in a label shows as text. The strip, when given, takes a line of its own under the first.
// A non-empty note draws under the row as an alert. A state given with a glyph draws that StateGlyph before its pill.
export function TitleRow({
  crumbs,
  decoration,
  onBack,
  state,
  glyph,
  engine,
  strip,
  note,
  children,
}: {
  crumbs: Crumb[];
  decoration?: ComponentChildren;
  onBack?: () => void;
  state?: string;
  glyph?: string;
  engine?: string;
  strip?: ComponentChildren;
  note?: string;
  children?: ComponentChildren;
}): JSX.Element {
  const last = crumbs.length - 1;
  return (
    <>
      <header class="title-row">
        {decoration}
        <div class="line1">
          {onBack === undefined ? null : (
            <button type="button" class="back" aria-label="back" onClick={() => onBack()}>
              ‹
            </button>
          )}
          <nav class="crumbs" aria-label="where">
            {crumbs.map((crumb, index) => (
              <Fragment key={index}>
                {index > 0 && (
                  <>
                    {" "}
                    <span class="sep">›</span>{" "}
                  </>
                )}
                {index === last ? (
                  <span
                    class={crumbClass("here", crumb.place)}
                    data-host={crumb.host}
                    title={typeof crumb.label === "string" ? crumb.label : undefined}
                    aria-current="page"
                  >
                    {crumb.label}
                  </span>
                ) : crumb.onGo === undefined ? (
                  <span class={crumbClass("", crumb.place)} data-host={crumb.host}>
                    {crumb.label}
                  </span>
                ) : (
                  <button type="button" class={crumbClass("", crumb.place)} data-host={crumb.host} onClick={() => crumb.onGo?.()}>
                    {crumb.label}
                  </button>
                )}
              </Fragment>
            ))}
          </nav>
          {state ? (
            <>
              {glyph === undefined ? null : <StateGlyph state={glyph} />}
              <span class="state">{state}</span>
            </>
          ) : null}
          <div class="acts">{children}</div>
        </div>
        {engine && <div class="session-engine">{engine}</div>}
        {strip}
      </header>
      {note ? (
        <p class="page-note" role="alert">
          {note}
        </p>
      ) : null}
    </>
  );
}
