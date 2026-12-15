package io.github.joshsymonds.orrery.ui

import android.content.ClipboardManager
import android.content.Context
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.UriHandler
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Reply
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.mainThreadComposeRule
import java.util.Base64
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private class RecordingUriHandler : UriHandler {
    val opened = mutableListOf<String>()

    override fun openUri(uri: String) {
        opened += uri
    }
}

private object NoAppUriHandler : UriHandler {
    override fun openUri(uri: String) {
        throw IllegalArgumentException("no app opens $uri")
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class MarkdownViewTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun setBody(markdown: String, uriHandler: UriHandler = RecordingUriHandler()) {
        val blocks = parseMarkdown(markdown)
        composeRule.setContent {
            MaterialTheme {
                CompositionLocalProvider(LocalUriHandler provides uriHandler) {
                    MarkdownBody(blocks)
                }
            }
        }
    }

    @Test
    fun copiesOriginalMarkdownAndIndividualBlockSources() {
        val diagram = "flowchart TB\n  A --> B"
        val response = "**Example**\n\n~~~mermaid\n$diagram\n~~~\n\n~~~js\n  a < b\n~~~"
        val context = ApplicationProvider.getApplicationContext<Context>()
        val clipboard = checkNotNull(context.getSystemService(ClipboardManager::class.java))
        composeRule.setContent {
            MaterialTheme {
                MarkdownBody(parseMarkdown(response), response = response)
            }
        }

        fun copy(label: String): String {
            composeRule.onNodeWithContentDescription(label).performClick()
            return clipboard.primaryClip?.getItemAt(0)?.text.toString()
        }
        assertEquals(response, copy("Copy response"))
        assertEquals(diagram, copy("Copy diagram"))
        assertEquals("  a < b", copy("Copy code"))
    }

    @Test
    fun liveMermaidShowsCopyableSource() {
        val source = "flowchart TB\n  A --> B"
        val blocks = parseMarkdown("~~~mermaid\n$source")
        composeRule.setContent { MarkdownBody(blocks, live = true) }
        composeRule.onNodeWithText(source).assertIsDisplayed()
        composeRule.onNodeWithContentDescription("Copy diagram").assertIsDisplayed()
    }

    @Test
    fun headingShowsItsTextWithoutHashMarkers() {
        setBody("## Synthetic heading")

        composeRule.onNodeWithText("Synthetic heading").assertIsDisplayed()
        composeRule.onAllNodesWithText("#", substring = true).assertCountEquals(0)
    }

    @Test
    fun quoteShowsItsTextWithoutArrowMarker() {
        setBody("> synthetic quote")

        composeRule.onNodeWithText("synthetic quote").assertIsDisplayed()
        composeRule.onAllNodesWithText(">", substring = true).assertCountEquals(0)
    }

    @Test
    fun paragraphShowsItsText() {
        setBody("synthetic paragraph")

        composeRule.onNodeWithText("synthetic paragraph").assertIsDisplayed()
    }

    @Test
    fun fencedBlockWithLanguageShowsItsCodeAndLabel() {
        setBody("```kotlin\nval synthetic = 1\n```")

        composeRule.onNodeWithText("val synthetic = 1", substring = true).assertIsDisplayed()
        composeRule.onNodeWithText("kotlin").assertIsDisplayed()
        composeRule.onAllNodes(hasText("", substring = true)).assertCountEquals(2)
    }

    @Test
    fun fencedBlockWithoutLanguageShowsOnlyItsCode() {
        setBody("```\nval synthetic = 1\n```")

        composeRule.onNodeWithText("val synthetic = 1", substring = true).assertIsDisplayed()
        composeRule.onAllNodes(hasText("", substring = true)).assertCountEquals(1)
    }

    @Test
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun workspaceImageDrawsAndFollowsTheEnclosingLink() {
        FakeOrreryServer().use { server ->
            val png = Base64.getDecoder().decode(
                "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
            )
            server.route("/conversation-image") { Reply.Raw(png) }
            val images = ConversationImages(OrreryClient(server.baseUrl), session = "session")
            val handler = RecordingUriHandler()
            composeRule.setContent {
                MaterialTheme {
                    CompositionLocalProvider(LocalImages provides images, LocalUriHandler provides handler) {
                        MarkdownBody(parseMarkdown("[![Preview](shots/screen.png)](https://example.com/docs)"))
                    }
                }
            }
            composeRule.awaitUntil("the workspace image appears") {
                composeRule.onAllNodesWithContentDescription("Preview").fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithContentDescription("Preview").performClick()
            assertEquals(listOf("https://example.com/docs"), handler.opened)
        }
    }

    @Test
    fun tappedLinkHandsItsExactUrlToTheUriHandlerOnce() {
        val handler = RecordingUriHandler()
        setBody("[docs](https://example.com/a)", handler)

        composeRule.onNodeWithText("docs").performClick()
        composeRule.waitForIdle()

        assertEquals(listOf("https://example.com/a"), handler.opened)
    }

    @Test
    fun linkThatNoAppOpensLeavesTheTextStanding() {
        setBody("[docs](https://example.com/a)", NoAppUriHandler)

        composeRule.onNodeWithText("docs").performClick()
        composeRule.waitForIdle()

        composeRule.onNodeWithText("docs").assertIsDisplayed()
    }

    @Test
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Config(qualifiers = "w411dp-h891dp-420dpi")
    fun tableWiderThanConstraintsRendersItsBodyRowWithoutThrowing() {
        val wideX = "x".repeat(14000)
        val wideY = "y".repeat(14000)
        setBody("| $wideX | $wideY |\n|---|---|\n| synthetic | cell |")

        composeRule.onAllNodesWithText(wideX).assertCountEquals(1)
        composeRule.onAllNodesWithText("synthetic").assertCountEquals(1)
    }

    @Test
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Config(qualifiers = "w411dp-h891dp-420dpi")
    fun headerOnlyWideTableRendersWithoutThrowing() {
        val wideX = "x".repeat(14000)
        val wideY = "y".repeat(14000)
        setBody("| $wideX | $wideY |\n|---|---|")

        composeRule.onAllNodesWithText(wideX).assertCountEquals(1)
    }
}
