package io.github.joshsymonds.orrery.ui.theme

import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.LocalMinimumInteractiveComponentSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb

internal class TabAccent(val color: Color, val glyph: String)

// Indices are stored on the phone. Append colours here and keep the order for new tabs separate.
internal val vadaRibbon = with(OrreryTokens.Palette) {
    listOf(bandPink, bandOrange, bandGold, bandGreen, bandBlue, bandViolet)
}

internal val tabPalette = with(OrreryTokens.Palette) {
    listOf(
        TabAccent(tabRose, "M1 4L8.6 18Q12 24 15.4 18L23 4M5.4 4L11 14Q12 16 13 14L18.6 4M9.7 4L12 8L14.3 4"),
        TabAccent(tabAmber, "M1 20L10 4M7 20L16 4M13 20L22 4"),
        TabAccent(tabMint, "M12 2A10 10 0 1 0 12 22A10 10 0 1 0 12 2ZM12 6.4A5.6 5.6 0 1 0 12 17.6A5.6 5.6 0 1 0 12 6.4Z"),
        TabAccent(tabSky, "M1 9Q6 2 12 7T23 5M1 14Q6 7 12 12T23 10M1 19Q6 12 12 17T23 15"),
        TabAccent(tabIris, "M2 21V12A10 10 0 0 1 22 12V21M6 21V12A6 6 0 0 1 18 12V21M10 21V12A2 2 0 0 1 14 12V21"),
        TabAccent(tabPink, "M3 10L10 3Q12 1 14 3L21 10Q23 12 21 14L14 21Q12 23 10 21L3 14Q1 12 3 10ZM7 12L12 7L17 12L12 17Z"),
        TabAccent(tabLime, "M2 22A20 20 0 0 1 22 2M6.5 22A15.5 15.5 0 0 1 22 6.5M11 22A11 11 0 0 1 22 11M15.5 22A6.5 6.5 0 0 1 22 15.5"),
        TabAccent(tabAqua, "M2 3H13A9 9 0 0 1 13 21H2M2 7H13A5 5 0 0 1 13 17H2M2 11H13Q15 12 13 13H2"),
        TabAccent(tabCoral, "M12 12C-9 12 12 -9 12 12C12 -9 33 12 12 12C33 12 12 33 12 12C12 33 -9 12 12 12Z"),
        TabAccent(tabLemon, "M1 11H6Q8 11 10 8L12 5Q14 2 16 2H23M1 16H6Q8 16 10 13L12 10Q14 7 16 7H23M1 21H6Q8 21 10 18L12 15Q14 12 16 12H23"),
    )
}
internal val tabAccents = tabPalette.map { "#" + it.color.toArgb().toUInt().toString(16).takeLast(6) }
internal val tabAssignmentOrder = listOf(0, 2, 4, 1, 3, 6, 5, 7, 8, 9)

// The workspace shares provider and quota-window colours with the desktop usage bar.
internal object UsageColors {
    val gemini = OrreryTokens.Palette.blue
    val claude = OrreryTokens.Palette.peach
    val codex = OrreryTokens.Palette.teal
    val muse = OrreryTokens.Palette.mauve
    val current = OrreryTokens.Palette.blue
    val weekly = OrreryTokens.Palette.mauve
    val additional = OrreryTokens.Palette.teal
    val active = OrreryTokens.Palette.teal
}

val OrreryColorScheme = darkColorScheme(
    background = OrreryTokens.Surface.page,
    onBackground = OrreryTokens.Ink.one,
    surface = OrreryTokens.Surface.raised,
    onSurface = OrreryTokens.Ink.one,
    surfaceVariant = OrreryTokens.Surface.pressed,
    onSurfaceVariant = OrreryTokens.Ink.two,
    surfaceDim = OrreryTokens.Surface.side,
    surfaceBright = OrreryTokens.Surface.pressed,
    surfaceContainerLowest = OrreryTokens.Surface.side,
    surfaceContainerLow = OrreryTokens.Surface.well,
    surfaceContainer = OrreryTokens.Surface.overlay,
    surfaceContainerHigh = OrreryTokens.Surface.raised,
    surfaceContainerHighest = OrreryTokens.Surface.pressed,
    surfaceTint = OrreryTokens.Surface.raised,
    inverseSurface = OrreryTokens.Ink.one,
    inverseOnSurface = OrreryTokens.Surface.page,
    primary = OrreryTokens.Role.primary,
    onPrimary = OrreryTokens.Ink.onAccent,
    outline = OrreryTokens.Line.firm,
    outlineVariant = OrreryTokens.Line.soft,
    error = OrreryTokens.Role.bad,
    onError = OrreryTokens.Ink.onAccent,
)

val OrreryShapes = Shapes(
    extraSmall = RoundedCornerShape(OrreryTokens.Radius.one),
    small = RoundedCornerShape(OrreryTokens.Radius.two),
    medium = RoundedCornerShape(OrreryTokens.Radius.two),
    large = RoundedCornerShape(OrreryTokens.Radius.three),
    extraLarge = RoundedCornerShape(OrreryTokens.Radius.three),
)

@Composable
fun OrreryTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = OrreryColorScheme,
        typography = OrreryTypography,
        shapes = OrreryShapes,
        content = {
            CompositionLocalProvider(LocalMinimumInteractiveComponentSize provides OrreryTokens.Size.controlTouch) {
                content()
            }
        },
    )
}
