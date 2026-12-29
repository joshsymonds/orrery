package io.github.joshsymonds.orrery.ui.theme

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.LocalMinimumInteractiveComponentSize
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.assertHeightIsEqualTo
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import io.github.joshsymonds.orrery.R
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.Ask
import io.github.joshsymonds.orrery.ui.AskPhase
import io.github.joshsymonds.orrery.ui.MarkdownBody
import io.github.joshsymonds.orrery.ui.ToolCall
import io.github.joshsymonds.orrery.ui.ToolLine
import io.github.joshsymonds.orrery.ui.paneAsk
import io.github.joshsymonds.orrery.ui.parseMarkdown
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ThemeTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    @Test
    fun colorSchemeIsBuiltFromTokens() {
        assertEquals(VadaTokens.Surface.page, VadaColorScheme.background)
        assertEquals(VadaTokens.Surface.raised, VadaColorScheme.surface)
        assertEquals(VadaTokens.Role.primary, VadaColorScheme.primary)
        assertEquals(VadaTokens.Ink.one, VadaColorScheme.onSurface)
        assertEquals(VadaTokens.Line.firm, VadaColorScheme.outline)
        assertEquals(VadaTokens.Role.bad, VadaColorScheme.error)
    }

    @Test
    fun colorSchemeSurfaceRolesAreTheSurfaceTokens() {
        assertEquals(VadaTokens.Surface.side, VadaColorScheme.surfaceDim)
        assertEquals(VadaTokens.Surface.pressed, VadaColorScheme.surfaceBright)
        assertEquals(VadaTokens.Surface.side, VadaColorScheme.surfaceContainerLowest)
        assertEquals(VadaTokens.Surface.well, VadaColorScheme.surfaceContainerLow)
        assertEquals(VadaTokens.Surface.overlay, VadaColorScheme.surfaceContainer)
        assertEquals(VadaTokens.Surface.raised, VadaColorScheme.surfaceContainerHigh)
        assertEquals(VadaTokens.Surface.pressed, VadaColorScheme.surfaceContainerHighest)
        assertEquals(VadaTokens.Surface.raised, VadaColorScheme.surfaceTint)
        assertEquals(VadaTokens.Ink.one, VadaColorScheme.inverseSurface)
        assertEquals(VadaTokens.Surface.page, VadaColorScheme.inverseOnSurface)
    }

    @Test
    fun vadaThemeProvidesTokenSchemeToContent() {
        var provided: ColorScheme? = null
        composeRule.setContent {
            VadaTheme {
                provided = MaterialTheme.colorScheme
            }
        }
        composeRule.waitForIdle()
        assertSame(VadaColorScheme, provided)
    }

    @Test
    fun vadaThemeDrawsAMaterialButtonControlTouchHigh() {
        var minimum: Dp? = null
        composeRule.setContent {
            VadaTheme {
                // Measures the slot (touch target) the theme's minimum interactive size gives the Button, which draws its own surface at 40 dp inside that slot.
                Box(Modifier.testTag("control")) {
                    Button(onClick = {}) {
                        Box(Modifier.size(VadaTokens.Size.icon))
                    }
                }
                minimum = LocalMinimumInteractiveComponentSize.current
            }
        }
        composeRule.waitForIdle()
        assertEquals(VadaTokens.Size.controlTouch, minimum)
        composeRule.onNodeWithTag("control").assertHeightIsEqualTo(VadaTokens.Size.controlTouch)
    }

    @Test
    fun typographyIsTheFiveTypeTokens() {
        val typography = VadaTypography
        assertEquals(VadaTokens.Type.display, typography.displayLarge)
        assertEquals(VadaTokens.Type.display, typography.displayMedium)
        assertEquals(VadaTokens.Type.display, typography.displaySmall)
        assertEquals(VadaTokens.Type.title, typography.headlineLarge)
        assertEquals(VadaTokens.Type.title, typography.headlineMedium)
        assertEquals(VadaTokens.Type.title, typography.headlineSmall)
        assertEquals(VadaTokens.Type.title, typography.titleLarge)
        assertEquals(VadaTokens.Type.title, typography.titleMedium)
        assertEquals(VadaTokens.Type.body, typography.titleSmall)
        assertEquals(VadaTokens.Type.body, typography.bodyLarge)
        assertEquals(VadaTokens.Type.body, typography.bodyMedium)
        assertEquals(VadaTokens.Type.small, typography.bodySmall)
        assertEquals(VadaTokens.Type.small, typography.labelLarge)
        assertEquals(VadaTokens.Type.small, typography.labelMedium)
        assertEquals(VadaTokens.Type.small, typography.labelSmall)
    }

    @Test
    fun labelAndCodeTypeAreVadaMono() {
        assertEquals(VadaMono, VadaTokens.Type.label.fontFamily)
        assertEquals(VadaMono, VadaTokens.Type.code.fontFamily)
    }

    @Test
    fun shapesAreTheThreeRadii() {
        assertEquals(RoundedCornerShape(VadaTokens.Radius.one), VadaShapes.extraSmall)
        assertEquals(RoundedCornerShape(VadaTokens.Radius.two), VadaShapes.small)
        assertEquals(RoundedCornerShape(VadaTokens.Radius.two), VadaShapes.medium)
        assertEquals(RoundedCornerShape(VadaTokens.Radius.three), VadaShapes.large)
        assertEquals(RoundedCornerShape(VadaTokens.Radius.three), VadaShapes.extraLarge)
    }

    @Test
    fun labelCaseFollowsTheLabelCapsFlag() {
        val expected = if (VadaTokens.Type.labelCaps) "WORKING" else "Working"
        assertEquals(expected, "Working".inLabelCase())
    }

    @Test
    fun vadaMonoResolvesRegularBoldAndItalicResources() {
        assertEquals(
            FontFamily(
                Font(R.font.vada_mono_regular, FontWeight.Normal, FontStyle.Normal),
                Font(R.font.vada_mono_bold, FontWeight.Bold, FontStyle.Normal),
                Font(R.font.vada_mono_italic, FontWeight.Normal, FontStyle.Italic),
            ),
            VadaMono,
        )
    }

    @Test
    fun interResolvesRegularBoldAndItalicResources() {
        assertEquals(
            FontFamily(
                Font(R.font.inter_regular, FontWeight.Normal, FontStyle.Normal),
                Font(R.font.inter_bold, FontWeight.Bold, FontStyle.Normal),
                Font(R.font.inter_italic, FontWeight.Normal, FontStyle.Italic),
            ),
            VadaInter,
        )
    }

    @Test
    fun everyTypographyStyleInsideVadaThemeUsesInter() {
        var styles: List<Pair<String, TextStyle>>? = null
        composeRule.setContent {
            VadaTheme {
                val typography = MaterialTheme.typography
                styles = listOf(
                    "displayLarge" to typography.displayLarge,
                    "displayMedium" to typography.displayMedium,
                    "displaySmall" to typography.displaySmall,
                    "headlineLarge" to typography.headlineLarge,
                    "headlineMedium" to typography.headlineMedium,
                    "headlineSmall" to typography.headlineSmall,
                    "titleLarge" to typography.titleLarge,
                    "titleMedium" to typography.titleMedium,
                    "titleSmall" to typography.titleSmall,
                    "bodyLarge" to typography.bodyLarge,
                    "bodyMedium" to typography.bodyMedium,
                    "bodySmall" to typography.bodySmall,
                    "labelLarge" to typography.labelLarge,
                    "labelMedium" to typography.labelMedium,
                    "labelSmall" to typography.labelSmall,
                )
            }
        }
        composeRule.waitForIdle()
        val captured = checkNotNull(styles)
        assertEquals(15, captured.size)
        captured.forEach { (name, style) ->
            assertEquals(name, VadaInter, style.fontFamily)
        }
    }

    @Test
    fun markdownCodeBlockDrawsInVadaMonoAtTheCodeSize() {
        setInTheme { MarkdownBody(parseMarkdown("```\nsynthetic code block\n```")) }

        val style = textLayoutOf("synthetic code block").layoutInput.style
        assertEquals(VadaMono, style.fontFamily)
        assertEquals(VadaTokens.Type.code.fontSize, style.fontSize)
    }

    @Test
    fun replyParagraphDrawsInInterAndItsInlineCodeInVadaMonoAtTheCodeSize() {
        setInTheme { MarkdownBody(parseMarkdown("synthetic reply with `synthetic code` inline")) }

        val layout = textLayoutOf("synthetic reply with synthetic code inline")
        assertEquals(VadaInter, layout.layoutInput.style.fontFamily)
        val code = codeSpanOf(layout, "synthetic code")
        assertEquals(VadaMono, code.fontFamily)
        assertEquals(VadaTokens.Type.code.fontSize, code.fontSize)
    }

    @Test
    fun askCommandDrawsInVadaMonoAtTheCodeSize() {
        val model = checkNotNull(paneAsk(waitingPane("""{"tool":"Bash","input":{"command":"echo synthetic"}}""")))
        setInTheme {
            Ask(
                model = model,
                now = NOW,
                phase = AskPhase.OPEN,
                picked = null,
                note = "",
                onAnswer = null,
                onNotNow = null,
                onBringBack = null,
                onDecline = null,
                onArchive = null,
            )
        }

        val style = textLayoutOf("echo synthetic").layoutInput.style
        assertEquals(VadaMono, style.fontFamily)
        assertEquals(VadaTokens.Type.code.fontSize, style.fontSize)
    }

    @Test
    fun toolLineInputDrawsInVadaMonoAtTheCodeSize() {
        val call = ToolCall(id = "call-1", name = "Read", input = "synthetic input", result = null, error = false)
        setInTheme { ToolLine(call, expanded = emptySet(), onToggle = {}) }

        val style = textLayoutOf("synthetic input").layoutInput.style
        assertEquals(VadaMono, style.fontFamily)
        assertEquals(VadaTokens.Type.code.fontSize, style.fontSize)
    }

    private fun setInTheme(content: @Composable () -> Unit) {
        composeRule.setContent { VadaTheme { content() } }
        composeRule.waitForIdle()
    }

    /** The text layout of the one node that reads [text], in the unmerged tree. */
    private fun textLayoutOf(text: String): TextLayoutResult {
        val layouts = mutableListOf<TextLayoutResult>()
        val node = composeRule.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode()
        checkNotNull(node.config[SemanticsActions.GetTextLayoutResult].action).invoke(layouts)
        return layouts.single()
    }

    /** The style of the one span of [layout] that covers exactly [code]. */
    private fun codeSpanOf(layout: TextLayoutResult, code: String): SpanStyle {
        val annotated = layout.layoutInput.text
        return annotated.spanStyles.single { annotated.text.substring(it.start, it.end) == code }.item
    }

    private fun waitingPane(question: String): Pane = Pane(
        id = "%3",
        host = "example-host",
        session = "example-session",
        window = 1,
        pane = 2,
        cwd = "/home/user/alpha",
        command = "claude",
        state = "waiting",
        summary = "",
        label = "label-alpha",
        changed = NOW - 60,
        seen = 0L,
        question = question,
        questionHash = "hash-1",
    )

    private companion object {
        const val NOW = 1_700_000_000L
    }
}
