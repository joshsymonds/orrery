package io.github.joshsymonds.orrery.ui

import android.view.View
import android.view.ViewGroup
import android.widget.EditText
import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isEnabled
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitExactlyOne
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.StepsNudgeRequest
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import java.util.concurrent.CountDownLatch
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val SESSION_ID = "fedcba9876543210fedcba9876543210"
private const val DRAFT = "synthetic nudge draft"
private const val CHANGED = "$DRAFT, changed"
private const val NUDGE_PATH = "/orrery.v1.Steps/Nudge"
private const val NOT_KNOWN_NOTE = "nudge not known: it may have landed; nothing was resent"

/**
 * The race under which WorkerSessionTest's no-answer nudge test failed. A second Send of the same text is still in
 * flight when the draft is edited and Send tapped again. The field and Send are locked while a send is in flight, so
 * that tap is dropped, and the changed draft is nudged only once the in-flight send has ended. Here the second send is
 * held in flight by the test itself, so the condition holds every time and no timing decides it.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class NudgeNoAnswerRaceTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    @Test
    fun aNoAnswerNudgeShowsItsNoteKeepsItsDraftAndPostsOnceWhileItsSecondSendIsInFlight() {
        FakeOrreryServer().use { server ->
            server.drop(NUDGE_PATH)
            val client = OrreryClient(server.baseUrl)
            val steps = StepCalls(client, SESSION_ID)
            val draft = DockDraft()
            val sends = AtomicInteger()
            val secondSendInFlight = CountDownLatch(1)
            val releaseSecondSend = CountDownLatch(1)
            composeRule.setContent {
                MaterialTheme {
                    DockBox(
                        draft = draft,
                        client = client,
                        paneId = SESSION_ID,
                        paneHost = "",
                        status = { Text(steps.outcome.orEmpty()) },
                        send = { text ->
                            // The second send of the text stays in flight until the test has tapped Send again.
                            if (sends.incrementAndGet() == 2) {
                                secondSendInFlight.countDown()
                                releaseSecondSend.await()
                            }
                            steps.nudge(text)
                            SentMessage(id = "", queued = false)
                        },
                    )
                }
            }
            composeRule.waitForIdle()
            try {
                setDraft(DRAFT)
                composeRule.onNodeWithText("Send").performClick()
                composeRule.awaitExactlyOne(hasText(NOT_KNOWN_NOTE))
                assertEquals("the draft is kept", DRAFT, draft.text)
                assertEquals("one Nudge POST", 1, countNudgePosts(server))

                // The same text again: its send is in flight, so the field and Send are locked.
                composeRule.onNodeWithText("Send").performClick()
                composeRule.waitForIdle()
                secondSendInFlight.await()
                composeRule.onNodeWithText("Send").assertIsNotEnabled()

                // The changed draft is edited and Send tapped while the lock holds: the tap is dropped, not posted.
                setDraft(CHANGED)
                composeRule.onNodeWithText("Send").performClick()
                composeRule.waitForIdle()
                assertEquals("the second send posts nothing and the drop posts nothing", 1, countNudgePosts(server))
                assertEquals("the changed draft is kept", CHANGED, draft.text)
            } finally {
                releaseSecondSend.countDown()
            }

            composeRule.awaitExactlyOne(hasText("Send") and isEnabled())
            assertEquals("the second send's failure keeps the changed draft", CHANGED, draft.text)
            composeRule.awaitExactlyOne(hasText(NOT_KNOWN_NOTE))

            composeRule.onNodeWithText("Send").performClick()
            composeRule.awaitUntil("the changed draft is nudged") { nudgedTexts(server) == listOf(DRAFT, CHANGED) }
        }
    }

    private fun countNudgePosts(server: FakeOrreryServer): Int =
        server.requests.count { it.method == "POST" && it.rawPath == NUDGE_PATH }

    private fun nudgedTexts(server: FakeOrreryServer): List<String> =
        server.requests.filter { it.method == "POST" && it.rawPath == NUDGE_PATH }
            .map { StepsNudgeRequest.parseFrom(it.body).text }

    private fun setDraft(text: String) {
        composeRule.runOnUiThread { editField().setText(text) }
        composeRule.waitForIdle()
    }

    private fun editField(): EditText =
        checkNotNull(findEditText(composeRule.activity.window.decorView)) { "DockBox must host an EditText" }

    private fun findEditText(view: View): EditText? {
        if (view is EditText) {
            return view
        }
        if (view is ViewGroup) {
            for (index in 0 until view.childCount) {
                findEditText(view.getChildAt(index))?.let { return it }
            }
        }
        return null
    }
}
