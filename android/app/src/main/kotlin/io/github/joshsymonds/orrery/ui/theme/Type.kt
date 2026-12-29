package io.github.joshsymonds.orrery.ui.theme

import androidx.compose.material3.Typography
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import io.github.joshsymonds.orrery.R

internal val VadaSans = FontFamily(
    Font(R.font.vada_black, FontWeight.Black),
    Font(R.font.vada_bold, FontWeight.Bold),
)

val VadaMono = FontFamily(
    Font(R.font.vada_mono_regular, FontWeight.Normal, FontStyle.Normal),
    Font(R.font.vada_mono_bold, FontWeight.Bold, FontStyle.Normal),
    Font(R.font.vada_mono_italic, FontWeight.Normal, FontStyle.Italic),
)

val VadaInter = FontFamily(
    Font(R.font.inter_regular, FontWeight.Normal, FontStyle.Normal),
    Font(R.font.inter_bold, FontWeight.Bold, FontStyle.Normal),
    Font(R.font.inter_italic, FontWeight.Normal, FontStyle.Italic),
)

// Lazy because VadaTokens.Type reads VadaMono and VadaInter from this file: built eagerly, the typography could read Type before Type has finished initialising.
val VadaTypography: Typography by lazy {
    Typography(
        displayLarge = VadaTokens.Type.display,
        displayMedium = VadaTokens.Type.display,
        displaySmall = VadaTokens.Type.display,
        headlineLarge = VadaTokens.Type.title,
        headlineMedium = VadaTokens.Type.title,
        headlineSmall = VadaTokens.Type.title,
        titleLarge = VadaTokens.Type.title,
        titleMedium = VadaTokens.Type.title,
        titleSmall = VadaTokens.Type.body,
        bodyLarge = VadaTokens.Type.body,
        bodyMedium = VadaTokens.Type.body,
        bodySmall = VadaTokens.Type.small,
        labelLarge = VadaTokens.Type.small,
        labelMedium = VadaTokens.Type.small,
        labelSmall = VadaTokens.Type.small,
    )
}

// Compose's TextStyle has no caps, so text drawn in type.label is cased here.
fun String.inLabelCase(): String = if (VadaTokens.Type.labelCaps) uppercase() else this
