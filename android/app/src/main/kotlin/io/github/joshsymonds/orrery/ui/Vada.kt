package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.em
import io.github.joshsymonds.orrery.R
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens as T
import io.github.joshsymonds.orrery.ui.theme.TabAccent

private val dmSans = FontFamily(
    Font(R.font.vada_black, FontWeight.Black),
    Font(R.font.vada_bold, FontWeight.Bold),
)
internal val vadaTitle = T.Type.body.copy(fontFamily = dmSans, fontWeight = FontWeight.Black, letterSpacing = (-0.02).em)

private val ribbon = listOf(0xFFFF4080, 0xFFFF592F, 0xFFFFB619, 0xFF31D799, 0xFF1CBCF3, 0xFF8363FF).map { Color(it) }

// The six stripes turn up at the right edge. The conversation header uses the shorter arc.
internal fun Modifier.stationEdge(compact: Boolean = false) = drawWithCache {
    val stroke = Stroke((if (compact) 1.28f else 1.65f) * density)
    val fade = size.width - (if (compact) 102f else 147f) * density
    val stripes = ribbon.mapIndexed { i, color ->
        val y = size.height - (if (compact) 8.4f - 1.42f * i else 12f - 2f * i) * density
        val x = size.width - (if (compact) 28f - .82f * i else 41f - 1.2f * i) * density
        val radius = (if (compact) 14f + .82f * i else 19f + 1.2f * i) * density
        val path = Path().apply {
            moveTo(size.width - 147 * density, y)
            lineTo(x, y)
            cubicTo(x + radius * .48f, y, x + radius * .76f, y - radius * .26f, x + radius, y - radius * .67f)
            lineTo(x + radius + 30 * density, y - radius * .67f - 52 * density)
        }
        val brush = Brush.horizontalGradient(
            listOf(Color.Transparent, color.copy(alpha = .68f), color.copy(alpha = .56f)), fade, size.width,
        )
        path to brush
    }
    onDrawWithContent {
        drawContent()
        clipRect {
            stripes.forEach { (path, brush) -> drawPath(path, brush, style = stroke) }
        }
    }
}

internal fun Modifier.vadaTab(color: Color) = drawWithCache {
    val brush = Brush.horizontalGradient(listOf(color, Color.Transparent), 0f, 54 * density)
    val stroke = Stroke(1.6f * density)
    val stripes = Path().apply {
        for (i in 0..2) {
            val inset = (1.5f + i * 2.6f) * density
            moveTo(inset, size.height)
            lineTo(inset, 14 * density)
            quadraticTo(inset, inset, 14 * density, inset)
            lineTo(54 * density, inset)
        }
    }
    onDrawBehind { drawPath(stripes, brush, style = stroke) }
}

@Composable
internal fun TabMark(accent: TabAccent) {
    val glyph = remember(accent) { PathParser().parsePathString(accent.glyph).toPath() }
    Canvas(Modifier.size(T.Size.glyph)) {
        scale(size.width / 24f, pivot = Offset.Zero) {
            drawPath(glyph, accent.color, style = Stroke(2.6f, join = StrokeJoin.Round))
        }
    }
}
