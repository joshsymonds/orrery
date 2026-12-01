package io.github.joshsymonds.orrery.push

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.CHANNEL_ID
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DESIGN
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DESIGN_CONTRACT
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DESIGN_EPIC
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DESIGN_QUESTION
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_DESIGN_STEP
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_EPIC
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.EXTRA_STATE
import io.github.joshsymonds.orrery.push.PushNotifier.Companion.SILENT_CHANNEL_ID
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.unifiedpush.android.connector.data.PushMessage
import java.io.File

private const val DESIGN_FIXTURE_PATH = "../../internal/push/testdata/design_payloads.json"

// A design's notices reach the phone as pushes (round 8, android-design-notifications): each is shown with the title and
// body the server gives it, its design and part are carried to the tap, a question, a cannot-start and a proposed contract
// sound while a release is silent, and a clear naming the design's part removes its push. The payloads are the ones
// internal/push's fixture test pins.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class OrreryPushServiceDesignTest {
    private val application = ApplicationProvider.getApplicationContext<Context>()
    private val manager = application.getSystemService(NotificationManager::class.java)
    private val service: OrreryPushService =
        Robolectric.buildService(OrreryPushService::class.java).create().get()

    private val fixture = JSONObject(File(DESIGN_FIXTURE_PATH).readText())
    private val question = fixture.getJSONObject("question")
    private val contract = fixture.getJSONObject("contract")
    private val released = fixture.getJSONObject("released")
    private val clear = fixture.getJSONObject("clear")
    private val instance = "default"

    @Before
    fun setUp() {
        shadowOf(RuntimeEnvironment.getApplication()).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
    }

    private fun push(json: JSONObject) {
        service.onMessage(PushMessage(json.toString().toByteArray(Charsets.UTF_8), decrypted = true), instance)
    }

    private fun only(): Notification {
        val all = shadowOf(manager).allNotifications
        assertEquals(1, all.size)
        return all.single()
    }

    private fun tapOf(notification: Notification): Intent {
        val intent = shadowOf(notification.contentIntent).savedIntent
        assertNotNull(intent)
        return intent
    }

    private fun titleOf(notification: Notification): String =
        notification.extras.getCharSequence(Notification.EXTRA_TITLE).toString()

    private fun textOf(notification: Notification): String =
        notification.extras.getCharSequence(Notification.EXTRA_TEXT).toString()

    @Test
    fun aDesignsQuestionIsShownWithItsTitleAndBodyAndSounds() {
        push(question)

        val posted = only()
        assertEquals("Tide alerts · Q2", titleOf(posted))
        assertEquals("Which port do the office's alerts go to?", textOf(posted))
        assertEquals(CHANNEL_ID, posted.channelId)
        assertEquals(listOf("Open"), posted.actions.orEmpty().map { it.title.toString() })
    }

    @Test
    fun aQuestionsTapCarriesItsDesignAndQuestionAndNoEpic() {
        push(question)

        val tap = tapOf(only())
        assertEquals("demo-0a1b2c3/tide-alerts", tap.getStringExtra(EXTRA_DESIGN))
        assertEquals("Q2", tap.getStringExtra(EXTRA_DESIGN_QUESTION))
        assertEquals("", tap.getStringExtra(EXTRA_DESIGN_EPIC))
        assertEquals("", tap.getStringExtra(EXTRA_DESIGN_CONTRACT))
        assertEquals("", tap.getStringExtra(EXTRA_DESIGN_STEP))
        assertEquals("waiting", tap.getStringExtra(EXTRA_STATE))
        assertFalse(tap.hasExtra(EXTRA_EPIC))
    }

    @Test
    fun aProposedContractSoundsAndIsRead() {
        push(contract)

        val posted = only()
        assertEquals("Office alerts", titleOf(posted))
        assertEquals(CHANNEL_ID, posted.channelId)
        assertEquals(listOf("Read"), posted.actions.orEmpty().map { it.title.toString() })
        assertEquals("demo-0a1b2c3/office-alerts", tapOf(posted).getStringExtra(EXTRA_DESIGN_CONTRACT))
    }

    @Test
    fun aCannotStartNoticeSounds() {
        val held = JSONObject(contract.toString())
            .put("project", "Alert history cannot start")
            .put("summary", "held question Q3 is open")
        held.remove("design_contract")
        held.put("design_epic", "demo-0a1b2c3/alert-history")

        push(held)

        val posted = only()
        assertEquals("Alert history cannot start", titleOf(posted))
        assertEquals(CHANNEL_ID, posted.channelId)
        assertEquals(listOf("Open"), posted.actions.orEmpty().map { it.title.toString() })
    }

    @Test
    fun aReleaseIsSilentAndOffersNothing() {
        push(released)

        val posted = only()
        assertEquals("Change feed", titleOf(posted))
        assertEquals("epic released", textOf(posted))
        assertEquals(SILENT_CHANNEL_ID, posted.channelId)
        assertEquals(emptyList<String>(), posted.actions.orEmpty().map { it.title.toString() })
        val tap = tapOf(posted)
        assertEquals("demo-0a1b2c3/change-feed", tap.getStringExtra(EXTRA_DESIGN_EPIC))
        assertEquals("done", tap.getStringExtra(EXTRA_STATE))
    }

    @Test
    fun eachPartOfADesignIsItsOwnNotification() {
        push(question)
        push(contract)
        push(released)

        assertEquals(3, shadowOf(manager).allNotifications.size)
    }

    @Test
    fun aClearOfTheQuestionRemovesItsPushAndLeavesTheDesignsOthers() {
        push(question)
        push(contract)

        push(clear)

        assertEquals(listOf("Office alerts"), shadowOf(manager).allNotifications.map(::titleOf))
    }

    @Test
    fun aClearSeenBeforeThePushLeavesIt() {
        push(question)

        push(JSONObject(clear.toString()).put("seen", "1700000100"))

        assertEquals(1, shadowOf(manager).allNotifications.size)
    }
}
