package io.github.joshsymonds.orrery.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.NoticeRow
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * Where a design's notice lands on the phone (round 8, flows.md "Notices, and where each lands"; audit 1 N5): a question
 * at the message in the design's conversation that asks it, the steelman's choices and an epic that cannot start in that
 * conversation, proposed contracts and a release on the design as the sheet over it, and the design's own page when no
 * listed conversation works it.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class NoticeLandingTest {
    private companion object {
        const val NOW = 1_700_000_000L
        const val DESIGN_ID = "example-repo/tide-alerts"
        const val SESSION_ID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
        const val ORRERY_ID = "00000000000000000000000000000007"
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun row(
        state: String = "waiting",
        designEpic: String = "",
        designContract: String = "",
        designQuestion: String = "",
        designStep: String = "",
    ): NoticeRow = NoticeRow(
        pane = "",
        session = "",
        epic = "",
        alert = "",
        state = state,
        title = "",
        body = "",
        blockKind = "",
        blockRef = "",
        time = NOW,
        read = false,
        design = DESIGN_ID,
        designEpic = designEpic,
        designContract = designContract,
        designQuestion = designQuestion,
        designStep = designStep,
    )

    private fun pane(id: String, headless: Boolean, orreryId: String = ""): Pane = Pane(
        id = id,
        host = "example-host",
        session = "example-session",
        window = 0,
        pane = 0,
        cwd = "/home/user/tidepool",
        command = "claude",
        state = "working",
        summary = "",
        label = "",
        changed = NOW,
        seen = 0L,
        question = "",
        questionHash = "",
        headless = headless,
        orreryId = orreryId,
    )

    private val design = DesignRow(
        id = DESIGN_ID,
        title = "tide-alerts",
        conversation = SESSION_ID,
        created = NOW,
        ofOne = false,
        state = "",
        contracts = emptyList(),
    )

    private val session = pane(SESSION_ID, headless = true)

    // The landing of a notice row: its design key and state, as the notices page and a push's tap both hand them over.
    private fun landingOf(row: NoticeRow, tree: TreeData?): DesignLanding = designLandingOf(row.designKey, row.state, tree)

    private fun treeOf(panes: List<Pane>, designs: List<DesignRow> = listOf(design)): TreeData =
        TreeData(panes, emptySet(), emptyList(), emptyMap(), emptyList(), "", designs)

    @Test
    fun aQuestionLandsInItsConversationAtTheMessageThatAsks() {
        val landing = landingOf(row(designQuestion = "Q2"), treeOf(listOf(session)))

        assertEquals(DesignLanding.Conversation(session, asked = AskedQuestion(DESIGN_ID, "Q2")), landing)
    }

    @Test
    fun theSteelmansChoicesAndAnEpicThatCannotStartLandInTheConversation() {
        val tree = treeOf(listOf(session))

        assertEquals(DesignLanding.Conversation(session), landingOf(row(designStep = "example-step"), tree))
        assertEquals(DesignLanding.Conversation(session), landingOf(row(designEpic = "example-repo/alert-history"), tree))
    }

    @Test
    fun proposedContractsAndAReleaseLandOnTheDesignAsTheSheetOverItsConversation() {
        val tree = treeOf(listOf(session))
        val onDesign = DesignLanding.Conversation(session, sheet = SheetSubject.Thing(designLinkOf(design)))

        assertEquals(onDesign, landingOf(row(designContract = "example-repo/change-feed"), tree))
        assertEquals(onDesign, landingOf(row(state = "done", designEpic = "example-repo/change-feed"), tree))
    }

    @Test
    fun aTmuxPaneWorksTheDesignByItsOrreryId() {
        val tmux = pane("%4", headless = false, orreryId = ORRERY_ID)
        val tree = treeOf(listOf(session, tmux), listOf(design.copy(conversation = ORRERY_ID)))

        assertEquals(DesignLanding.Conversation(tmux), landingOf(row(designStep = "example-step"), tree))
    }

    @Test
    fun withNoListedConversationTheDesignsOwnPageOpens() {
        assertEquals(DesignLanding.Design(DESIGN_ID), landingOf(row(designQuestion = "Q2"), treeOf(emptyList())))
        assertEquals(DesignLanding.Design(DESIGN_ID), landingOf(row(designQuestion = "Q2"), treeOf(listOf(session), emptyList())))
        assertEquals(DesignLanding.Design(DESIGN_ID), landingOf(row(designQuestion = "Q2"), null))
    }

    // The conversation is brought to the asked question once, as soon as its entries draw the question's thread.
    @Test
    fun anAskedQuestionIsRevealedOnceItsThreadIsDrawn() {
        var entries by mutableStateOf<List<ConvoEntry>>(listOf(ConvoEntry.Reply("Earlier reply.", NOW)))
        val revealed = mutableListOf<String>()
        composeRule.setContent {
            MaterialTheme { RevealAsked(AskedQuestion(DESIGN_ID, "Q2"), entries) { revealed += it } }
        }
        composeRule.waitForIdle()
        assertEquals(emptyList<String>(), revealed)

        entries = entries + ConvoEntry.DesignQuestion(DESIGN_ID, "Q2", NOW)
        composeRule.waitForIdle()
        entries = entries + ConvoEntry.Reply("Later reply.", NOW)
        composeRule.waitForIdle()

        assertEquals(listOf("design-question:$DESIGN_ID:Q2"), revealed)
    }
}
