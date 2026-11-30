package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import io.github.joshsymonds.orrery.ui.theme.OrreryMono
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens

/** The style of machine text inside words: the mono face in the code ink, as round 8 draws `code` (F3). */
internal val CODE_SPAN_STYLE = SpanStyle(
    color = OrreryTokens.Prose.code,
    fontFamily = OrreryMono,
    fontSize = OrreryTokens.Type.code.fontSize,
)

/** The style of an id or a name a sentence names in bold. */
internal val BOLD_SPAN_STYLE = SpanStyle(fontWeight = OrreryTokens.Font.Weight.bold)

// A span of code: what is between a pair of backticks, with nothing but non-backticks inside.
private val CODE_SPAN = Regex("`([^`]+)`")

/**
 * [text] with each `code` span drawn as code and its backticks dropped, so a path or a command a scout, a finding or an
 * approach cites is machine text (F3; Inline in web/src/designpage.tsx). Nothing else in the text is read as markup.
 */
internal fun codeSpans(text: String): AnnotatedString = buildAnnotatedString {
    var at = 0
    CODE_SPAN.findAll(text).forEach { match ->
        append(text.substring(at, match.range.first))
        withStyle(CODE_SPAN_STYLE) { append(match.groupValues[1]) }
        at = match.range.last + 1
    }
    append(text.substring(at))
}

/** [text] whole as code, for a command or a file and line that is machine text all through. */
internal fun codeText(text: String): AnnotatedString = buildAnnotatedString { withStyle(CODE_SPAN_STYLE) { append(text) } }
