package io.github.joshsymonds.orrery.ui

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.push.PushEvent
import io.github.joshsymonds.orrery.push.PushNotifier
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.CHANNEL_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.notificationId
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

// A session whose state the server sends as "lost" is drawn as one whose process was lost: its words, its placeholder,
// its Resume, its inbox glyph, its notice words and its push title. Every check starts from state "lost" alone.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SessionLostTest {
    private companion object {
        const val NOW = 1_000_000L
        const val NAME = "the auth work"
        const val HOST = "devbox"
        const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        const val LOST_WORD = "lost its process"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val manager = context.getSystemService(NotificationManager::class.java)

    private fun facts(state: String, reason: String = "", changed: Long = 0L) = DockFacts(
        kind = DockKind.SESSION,
        name = NAME,
        state = state,
        reason = reason,
        changed = changed,
    )

    private fun noticeRow(state: String): NoticeRow = NoticeRow(
        pane = "",
        session = SESSION_ID,
        epic = "",
        alert = "",
        state = state,
        title = "/home/user/gamma · $SESSION_ID",
        body = "",
        blockKind = "",
        blockRef = "",
        time = NOW,
        read = false,
    )

    private fun pane(state: String) = Pane(
        id = SESSION_ID,
        host = HOST,
        session = "",
        window = 0,
        pane = 0,
        cwd = "/home/user/gamma",
        command = "",
        state = state,
        summary = "",
        label = "Gamma",
        changed = NOW - 120,
        seen = 0L,
        question = "",
        questionHash = "",
        headless = true,
        orreryId = SESSION_ID,
    )

    @Test
    fun `SessionLost state line says lost its process with its reason and age, and offers Resume`() {
        assertEquals(
            StateLine("lost", LOST_WORD, "", "· tool timed out · 2h ago", "", DockControl.RESUME),
            stateLine(facts("lost", reason = "tool timed out", changed = NOW - 7_200), NOW, ZoneOffset.UTC),
        )
    }

    @Test
    fun `SessionLost state line with no reason or change says only lost its process and offers Resume`() {
        assertEquals(
            StateLine("lost", LOST_WORD, "", "", "", DockControl.RESUME),
            stateLine(facts("lost"), NOW, ZoneOffset.UTC),
        )
    }

    @Test
    fun `SessionLost placeholder says it lost its process and says what to do next`() {
        assertEquals(
            "the auth work lost its process. Resume it, or say what to do next",
            dockPlaceholder(facts("lost")),
        )
    }

    @Test
    fun `SessionLost notice words say lost its process as the state's words`() {
        val words = noticeWordsOf(noticeRow("lost"), null, NOW)

        assertEquals(NoticeLead.State("lost"), words.lead)
        assertEquals("/home/user/gamma", words.name)
        assertEquals(LOST_WORD, words.words)
    }

    @Test
    fun `SessionLost push title says lost its process on the alerting channel`() {
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val event = PushEvent(
            pane = "",
            host = HOST,
            project = "orrery-demo",
            state = "lost",
            summary = "Build finished",
            label = "build",
            question = "",
            questionHash = "",
            session = SESSION_ID,
        )

        PushNotifier(context).show(event)

        val notification = shadowOf(manager).getNotification(null, notificationId(HOST, SESSION_ID))
        assertEquals("orrery-demo · lost its process", notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString())
        assertEquals(CHANNEL_ID, notification.channelId)
    }

    @Test
    fun `SessionLost dock draws lost its process with Resume and no Interrupt, and Resume calls onResume`() {
        var resumes = 0
        val line = stateLine(facts("lost", reason = "tool timed out", changed = NOW - 7_200), NOW, ZoneOffset.UTC)
        composeRule.setContent {
            MaterialTheme {
                DockStateLine(line = line, onInterrupt = {}, onResume = { resumes++ })
            }
        }

        composeRule.onNodeWithTag("dock-word").assertTextEquals(LOST_WORD)
        composeRule.onNodeWithText("Resume").assertIsDisplayed()
        composeRule.onAllNodesWithTag("dock-interrupt").assertCountEquals(0)
        composeRule.onNodeWithTag("dock-resume").performClick()

        composeRule.runOnIdle {
            check(resumes == 1) { "resumes=$resumes" }
        }
    }

    @Test
    fun `SessionLost inbox row draws a lost glyph named lost its process in the interrupted colour`() {
        val convo = Convo(key = "session:$SESSION_ID", pane = pane("lost"), hung = emptyList(), folded = emptyList())
        composeRule.setContent {
            MaterialTheme {
                ConvoRowItem(
                    convo = convo,
                    now = NOW,
                    foldOpen = false,
                    onFold = {},
                    onOpen = {},
                    onLongPress = {},
                )
            }
        }

        val glyphs = composeRule.onAllNodes(
            hasContentDescription(LOST_WORD) and hasAnyAncestor(hasTestTag("convo:${convo.key}")),
            useUnmergedTree = true,
        ).fetchSemanticsNodes()

        assertEquals(1, glyphs.size)
        assertEquals(listOf(OrreryTokens.State.interrupted), glyphs.mapNotNull { it.config.getOrNull(GlyphColourKey) })
    }
}
