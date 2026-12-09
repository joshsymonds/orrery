package io.github.joshsymonds.orrery.magnum

import android.content.Context
import android.content.Intent
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.MainActivity
import io.github.joshsymonds.orrery.ServerSettings
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.magnum.arrange.ArrangeEntry
import io.github.joshsymonds.orrery.magnum.ask.AskEntry
import io.github.joshsymonds.orrery.magnum.cards.CardsEntry
import io.github.joshsymonds.orrery.magnum.conversation.ConversationEntry
import io.github.joshsymonds.orrery.magnum.field.FieldEntry
import io.github.joshsymonds.orrery.magnum.surfaces.SurfacesEntry
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.android.controller.ActivityController

private const val PANES_PATH = "/orrery.v1.Panes/List"
private const val EPICS_LIST_PATH = "/orrery.v1.Epics/List"

// The round 11 wireframe's sample ids (alchemy-mobile's world.js and real.js): the conversation Mars, the design
// engine-stalls and its part epics-never-stall.
private const val CONVERSATION_ID = "d8cfd49a"
private const val DESIGN_ID = "engine-stalls"
private const val PART_ID = "epics-never-stall"

private const val FIELD_TAG = "magnum-field"
private const val CARDS_TAG = "magnum-cards"
private const val CONVERSATION_TAG = "magnum-conversation"
private const val ASK_TAG = "magnum-ask"
private const val SURFACES_TAG = "magnum-surfaces"
private const val ARRANGE_TAG = "magnum-arrange"
private val PLACEHOLDER_TAGS = listOf(FIELD_TAG, CARDS_TAG, CONVERSATION_TAG, ASK_TAG, SURFACES_TAG, ARRANGE_TAG)

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class MagnumShellRoutesTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    private lateinit var context: Context
    private lateinit var server: FakeOrreryServer

    /** Every activity a test launched, destroyed after it so no screen keeps composing into the next test. */
    private val launched = mutableListOf<ActivityController<MainActivity>>()

    @Before
    fun pointSettingsAtFakeServer() {
        context = ApplicationProvider.getApplicationContext()
        context.getSharedPreferences("orrery-settings", Context.MODE_PRIVATE).edit().clear().commit()
        server = FakeOrreryServer()
        ServerSettings(context).saveServerUrl(server.baseUrl)
        server.respond(PANES_PATH, PanesListResponse.getDefaultInstance())
        server.respond(EPICS_LIST_PATH, EpicsListResponse.getDefaultInstance())
    }

    @After
    fun closeServer() {
        launched.forEach { it.pause().stop().destroy() }
        server.close()
    }

    private fun countNodes(matcher: SemanticsMatcher): Int =
        composeRule.onAllNodes(matcher, useUnmergedTree = true).fetchSemanticsNodes().size

    private fun assertPlaceholder(tag: String, text: String) {
        composeRule.onNodeWithTag(tag).assertIsDisplayed().assertTextEquals(text)
    }

    @Test
    fun fieldRouteIsTheFieldAndNotAPiece() {
        assertEquals(MagnumRoute.Field, MagnumRoute.Field)
        assertNotEquals(MagnumRoute.Field, MagnumRoute.Piece(DESIGN_ID))
    }

    @Test
    fun pieceRouteOpensThePieceItNames() {
        val route = MagnumRoute.Piece(PART_ID)

        assertEquals(PART_ID, route.id)
        assertEquals(route, MagnumRoute.Piece(PART_ID))
        assertNotEquals(route, MagnumRoute.Piece(DESIGN_ID))
    }

    @Test
    fun conversationRouteCarriesThePieceItIsAskedAbout() {
        val bare = MagnumRoute.Conversation(CONVERSATION_ID)
        val asked = MagnumRoute.Conversation(CONVERSATION_ID, about = PART_ID)

        assertNull(bare.about)
        assertEquals(PART_ID, asked.about)
        assertEquals(asked, MagnumRoute.Conversation(CONVERSATION_ID, about = PART_ID))
        assertNotEquals(bare, asked)
    }

    @Test
    fun askRouteIsTheAskAboutItsPartAndNotThePieceCard() {
        val ask = MagnumRoute.Ask(PART_ID)

        assertEquals(PART_ID, ask.part)
        assertNotEquals(ask, MagnumRoute.Piece(PART_ID))
    }

    @Test
    fun fieldEntryDrawsItsPlaceholder() {
        composeRule.setContent { FieldEntry() }

        assertPlaceholder(FIELD_TAG, "Magnum field")
    }

    @Test
    fun cardsEntryDrawsItsPlaceholder() {
        composeRule.setContent { CardsEntry() }

        assertPlaceholder(CARDS_TAG, "Magnum cards")
    }

    @Test
    fun conversationEntryDrawsItsPlaceholder() {
        composeRule.setContent { ConversationEntry() }

        assertPlaceholder(CONVERSATION_TAG, "Magnum conversation")
    }

    @Test
    fun askEntryDrawsItsPlaceholder() {
        composeRule.setContent { AskEntry() }

        assertPlaceholder(ASK_TAG, "Magnum ask")
    }

    @Test
    fun surfacesEntryDrawsItsPlaceholder() {
        composeRule.setContent { SurfacesEntry() }

        assertPlaceholder(SURFACES_TAG, "Magnum surfaces")
    }

    @Test
    fun arrangeEntryDrawsItsPlaceholder() {
        composeRule.setContent { ArrangeEntry() }

        assertPlaceholder(ARRANGE_TAG, "Magnum arrange")
    }

    @Test
    fun launchStillShowsTodaysFirstScreenWithNoMagnumPlaceholder() {
        Robolectric.buildActivity(
            MainActivity::class.java,
            Intent(context, MainActivity::class.java),
        ).setup().also { launched += it }
        composeRule.awaitUntil("the home list's head") {
            countNodes(hasTestTag("inbox-head")) == 1
        }

        PLACEHOLDER_TAGS.forEach { tag ->
            assertTrue("$tag is drawn at launch", countNodes(hasTestTag(tag)) == 0)
        }
    }
}
