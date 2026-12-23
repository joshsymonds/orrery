package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The grid every glyph is drawn on, and the stroke it is drawn with, in the grid's units. */
private const val GLYPH_GRID = 16f
private const val GLYPH_STROKE = 1.5f

/**
 * Round 6's icons, the ones this client draws: each its path data on the 16 grid, as web/src/glyphs.tsx and the round-6
 * wireframe's icons.js hold them. A [filled] path is filled, the rest are stroked.
 */
enum class Glyph(val path: String, val filled: Boolean = false) {
    FOLDER("M1.5 4V3h5l1.5 2h6.5v8h-13zM2 6.5h12"),
    TRASH("M2 4h12M6 4V2h4v2M4 5l.5 9h7L12 5M7 7v5M9 7v5"),
    FORWARD("M2 8h12M9 3l5 5-5 5"),
    CLAUDE("M8 1v14M1 8h14M3 3l10 10M3 13L13 3M1.5 5.3l13 5.4M5.3 1.5l5.4 13M1.5 10.7l13-5.4M5.3 14.5l5.4-13"),
    ANTIGRAVITY("M1 13C5 12 5 3 8 3s3 9 7 10M5 12q3-5 6 0"),
    MUSE("M2 7v2M5 4v8M8 1v14M11 4v8M14 7v2"),
    CLIPBOARD("M5.5 3.5H3v11h10v-11h-2.5M5.5 1.5h5v3h-5z"),
    SEARCH("M7 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM10 10l3.5 3.5"),
    BELL("M4 11V7.5a4 4 0 0 1 8 0V11l1 1.5H3zM6.5 13.5a1.5 1.5 0 0 0 3 0"),
    POOLS("M8 2l6 3-6 3-6-3zM2 8l6 3 6-3M2 11l6 3 6-3"),
    GEAR(
        "M8 5.8a2.2 2.2 0 1 0 0 4.4 2.2 2.2 0 0 0 0-4.4zM8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2M3.4 3.4l1.4 1.4" +
            "M11.2 11.2l1.4 1.4M3.4 12.6l1.4-1.4M11.2 4.8l1.4-1.4",
    ),
    PLUS("M8 3v10M3 8h10"),
    RETRY("M3.2 8a4.8 4.8 0 1 0 1.5-3.5M3 3v3.2h3.2"),
    MORE(
        "M3.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2zM8 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2z" +
            "M12.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2z",
        filled = true,
    ),
    /** Round 8's chevronRight, as icons.js:13 and web/src/glyphs.tsx:21 draw it: the end of a line that opens its thing. */
    CHEVRON_RIGHT("M6 3l5 5-5 5"),
    /** Round 8's chevronDown: the end of a line whose thing is open under it. */
    CHEVRON_DOWN("M3 6l5 5 5-5"),
    /** Round 8's send: the icon-only Send of a question's box. */
    SEND("M8 13V3M4 7l4-4 4 4"),
    /** Round 8's check: done, met, ok, accepted, chosen. */
    CHECK("M3.5 8.5l3 3 6-7"),
    /** Round 8's cross: rejected, struck, failed. */
    CROSS("M4.5 4.5l7 7M11.5 4.5l-7 7"),
    /** Round 8's doc: a contract. */
    DOC("M4 2h5l3 3v9H4zM9 2v3h3M6 8h4M6 11h4"),
    /** Round 8's chat: the conversation, and talking about a row in it. */
    CHAT("M3 3h10v7H8l-3 3v-3H3z"),
    /** Round 8's open: a thing that opens elsewhere. */
    OPEN("M6 4h6v6M12 4l-8 8"),
    /** Round 8's clock: time, a deferral, the Now section. */
    CLOCK("M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM8 5v3l2 1.5"),
    /** Round 8's shell: a command. */
    SHELL("M3 4l4 4-4 4M8.5 12H13"),
    /** Round 8's agent: the Director, and what it decided for the owner. */
    AGENT("M8 2l1.5 4.5L14 8l-4.5 1.5L8 14l-1.5-4.5L2 8l4.5-1.5z"),
    /** Round 8's warn: an error note, a step that cannot be undone, a concern. */
    WARN("M8 2.5l6 10.5H2zM8 6.5v3M8 11.2v.3"),
    /** Round 8's edit: a revision. */
    EDIT("M3 13l.5-2.5L11 3l2 2-7.5 7.5z"),
    /** Round 8's person: the owner. */
    PERSON("M8 2.5a2.5 2.5 0 1 0 0 5 2.5 2.5 0 0 0 0-5zM3 13.5c0-2.5 2.2-4 5-4s5 1.5 5 4"),
    /** Round 8's question: a question, a decision, a thing that waits on the owner. */
    QUESTION("M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2zM6.3 6.4a1.8 1.8 0 1 1 2.6 1.6c-.6.3-.9.7-.9 1.3M8 11.3v.2"),
    /** Round 8's steel: a steelman pass. */
    STEEL("M8 2l5 2v4c0 3-2.2 5-5 6-2.8-1-5-3-5-6V4zM5.8 8l1.6 1.6 2.9-3.2"),
    /** Round 8's lock: a frozen ledger, a pass that will not be used. */
    LOCK("M4.5 7.5h7V13h-7zM6 7.5V5.5a2 2 0 0 1 4 0v2"),
    /** Round 8's after: a link in the start order. */
    AFTER("M3 3v6a2 2 0 0 0 2 2h8M10 8l3 3-3 3"),
    /** Round 8's back, as icons.js draws it: the raised Back that leads a phone's title row. */
    BACK("M10 3 5 8l5 5"),
    /** Round 8's close: the X at the right of a sheet's head. */
    CLOSE("M4 4l8 8M12 4l-8 8"),
    /** Round 8's goal: the head of a running thing's "What it is for". */
    GOAL("M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM8 6a2 2 0 1 0 0 4 2 2 0 0 0 0-4z"),
    /** Round 8's design icon, as web/visual/wireframe/round8/js/icons.js draws it. */
    DESIGN(
        "M3.5 2.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM3.5 10.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3z" +
            "M12.5 6.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3zM5 4h1.5c2 0 2 4 4.5 4M5 12h1.5c2 0 2-4 4.5-4",
    ),
    /** Round 8's archive (icons.js): what became of a contract put away. */
    ARCHIVE("M2 3h12v3H2zM3 6v7h10V6M6.5 9h3"),
}

/** [glyph] at the icon size, in [color]. Decorative: whatever holds it names it. */
@Composable
fun GlyphIcon(glyph: Glyph, color: Color, modifier: Modifier = Modifier) {
    val path = remember(glyph) { PathParser().parsePathString(glyph.path).toPath() }
    Canvas(modifier = modifier.size(OrreryTokens.Size.icon)) {
        withTransform({ scale(size.width / GLYPH_GRID, size.height / GLYPH_GRID, pivot = Offset.Zero) }) {
            val style = if (glyph.filled) Fill else Stroke(GLYPH_STROKE, cap = StrokeCap.Round, join = StrokeJoin.Round)
            drawPath(path, color, style = style)
        }
    }
}

/**
 * Round 6's IconButton on touch: a quiet square a touch control wide, its [glyph] in the second ink, named [description]
 * for the reader since it shows no words. A [badge] draws over the glyph inside the button, so the reader hears it with
 * the name.
 */
@Composable
fun IconButton(
    glyph: Glyph,
    description: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    badge: @Composable BoxScope.() -> Unit = {},
) {
    Box(
        modifier = modifier
            .size(OrreryTokens.Size.controlTouch)
            .clip(RoundedCornerShape(OrreryTokens.Radius.two))
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        GlyphIcon(glyph, OrreryTokens.Ink.two)
        badge()
    }
}

/**
 * Round 8's raised icon button on touch (D7: Back and More on the phone are raised): a square a touch control wide on the
 * raised ground, its [glyph] in the first ink, named [description] for the reader since it shows no words.
 */
@Composable
fun RaisedIconButton(glyph: Glyph, description: String, onClick: () -> Unit, modifier: Modifier = Modifier) {
    Box(
        modifier = modifier
            .size(OrreryTokens.Size.controlTouch)
            .clip(RoundedCornerShape(OrreryTokens.Radius.two))
            .background(OrreryTokens.Surface.raised)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        GlyphIcon(glyph, OrreryTokens.Ink.one)
    }
}

/** Round 6's count on a control's corner: [count] on a round pill in the new role, at least a glyph square. */
@Composable
fun CountBadge(count: Int, modifier: Modifier = Modifier) {
    Text(
        text = count.toString(),
        modifier = modifier
            .defaultMinSize(minWidth = OrreryTokens.Space.sixteen, minHeight = OrreryTokens.Space.sixteen)
            .background(OrreryTokens.Role.new, RoundedCornerShape(OrreryTokens.Radius.round))
            .padding(horizontal = OrreryTokens.Space.four),
        color = OrreryTokens.Ink.onAccent,
        style = OrreryTokens.Type.label,
        textAlign = TextAlign.Center,
        maxLines = 1,
    )
}
