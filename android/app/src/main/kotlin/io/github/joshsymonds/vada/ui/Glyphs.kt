package io.github.joshsymonds.vada.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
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
import io.github.joshsymonds.vada.ui.theme.VadaTokens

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
    SHIPPER("M8 1l6 3.4v7.2L8 15l-6-3.4V4.4zM2 4.4L8 8l6-3.6M8 8v7M5 2.7l6 3.5v2.5"),
    TARGET("M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM8 6a2 2 0 1 0 0 4 2 2 0 0 0 0-4z"),
    SEARCH("M7 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM10 10l3.5 3.5"),
    BELL("M4 11V7.5a4 4 0 0 1 8 0V11l1 1.5H3zM6.5 13.5a1.5 1.5 0 0 0 3 0"),
    GEAR(
        "M8 5.8a2.2 2.2 0 1 0 0 4.4 2.2 2.2 0 0 0 0-4.4zM8 1.5v2M8 12.5v2M1.5 8h2M12.5 8h2M3.4 3.4l1.4 1.4" +
            "M11.2 11.2l1.4 1.4M3.4 12.6l1.4-1.4M11.2 4.8l1.4-1.4",
    ),
    PLUS("M8 3v10M3 8h10"),
    MORE(
        "M3.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2zM8 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2z" +
            "M12.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2z",
        filled = true,
    ),
    /** Round 8's chevronRight, as icons.js:13 and web/src/glyphs.tsx:21 draw it: the end of a line that opens its thing. */
    CHEVRON_RIGHT("M6 3l5 5-5 5"),
    /** Round 8's chevronDown: the end of a line whose thing is open under it. */
    CHEVRON_DOWN("M3 6l5 5 5-5"),
    /** Round 8's check: done, ok, chosen. */
    CHECK("M3.5 8.5l3 3 6-7"),
    /** Round 8's chat: the conversation, and talking about a row in it. */
    CHAT("M3 3h10v7H8l-3 3v-3H3z"),
    /** Round 8's clock: time. */
    CLOCK("M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM8 5v3l2 1.5"),
    /** Round 8's shell: a command. */
    SHELL("M3 4l4 4-4 4M8.5 12H13"),
    /** Round 8's agent: a native background agent. */
    AGENT("M8 2l1.5 4.5L14 8l-4.5 1.5L8 14l-1.5-4.5L2 8l4.5-1.5z"),
    /** Round 8's warn: an error note or a concern. */
    WARN("M8 2.5l6 10.5H2zM8 6.5v3M8 11.2v.3"),
    /** Round 8's question: a question that waits on the owner. */
    QUESTION("M8 2a6 6 0 1 0 0 12A6 6 0 0 0 8 2zM6.3 6.4a1.8 1.8 0 1 1 2.6 1.6c-.6.3-.9.7-.9 1.3M8 11.3v.2"),
    /** Round 8's back, as icons.js draws it: the raised Back that leads a phone's title row. */
    BACK("M10 3 5 8l5 5"),
    /** Round 8's close: the X at the right of a sheet's head. */
    CLOSE("M4 4l8 8M12 4l-8 8"),
}

/** [glyph] at the icon size, in [color]. Decorative: whatever holds it names it. */
@Composable
fun GlyphIcon(glyph: Glyph, color: Color, modifier: Modifier = Modifier) {
    val path = remember(glyph) { PathParser().parsePathString(glyph.path).toPath() }
    Canvas(modifier = modifier.size(VadaTokens.Size.icon)) {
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
            .size(VadaTokens.Size.controlTouch)
            .clip(RoundedCornerShape(VadaTokens.Radius.two))
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        GlyphIcon(glyph, VadaTokens.Ink.two)
        badge()
    }
}

/**
 * A circular icon button for Back and More on the phone, a touch control wide on the
 * raised ground, its [glyph] in the first ink, named [description] for the reader since it shows no words.
 */
@Composable
fun RaisedIconButton(glyph: Glyph, description: String, onClick: () -> Unit, modifier: Modifier = Modifier) {
    Box(
        modifier = modifier
            .size(VadaTokens.Size.controlTouch)
            .clip(CircleShape)
            .background(VadaTokens.Surface.raised)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        GlyphIcon(glyph, VadaTokens.Ink.one)
    }
}

/** Round 6's count on a control's corner: [count] on a round pill in the new role, at least a glyph square. */
@Composable
fun CountBadge(count: Int, modifier: Modifier = Modifier) {
    Text(
        text = count.toString(),
        modifier = modifier
            .defaultMinSize(minWidth = VadaTokens.Space.sixteen, minHeight = VadaTokens.Space.sixteen)
            .background(VadaTokens.Role.new, RoundedCornerShape(VadaTokens.Radius.round))
            .padding(horizontal = VadaTokens.Space.four),
        color = VadaTokens.Ink.onAccent,
        style = VadaTokens.Type.label,
        textAlign = TextAlign.Center,
        maxLines = 1,
    )
}
