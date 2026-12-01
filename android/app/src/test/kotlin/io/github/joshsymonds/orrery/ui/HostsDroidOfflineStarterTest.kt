package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performImeAction
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performTextInput
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ProposeResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StartProposal
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidOfflineStarterTest {
    private companion object {
        const val PROPOSE_PATH = "/orrery.v1.Picker/Propose"
        const val HOST_STATUS_PATH = "/orrery.v1.Host/Status"
        const val PROMPT = "Why is the roster page slow past forty shifts?"
        const val TIDEPOOL = "/home/user/code/tidepool"
        const val COMMONFRAME = "/home/user/work/commonframe"
        const val KELP = "/home/user/code/kelp"
        const val NONE_FIT = "No reachable host has a folder that fits this. Choose a host and type a folder."

        /** The fake clock, in unix seconds. The starter reads it instead of the system clock. */
        const val NOW = 1_700_000_000L
    }

    @get:Rule
    val composeRule = mainThreadComposeRule()

    private fun hostEntry(name: String, reachable: Boolean, heard: Long): HostEntry =
        HostEntry.newBuilder().setName(name).setReachable(reachable).setHeard(heard).build()

    private fun hostStatus(serving: String, vararg entries: HostEntry): HostStatusResponse =
        HostStatusResponse.newBuilder().setHost(serving).addAllHosts(entries.asList()).build()

    private fun proposal(host: String, dir: String): StartProposal =
        StartProposal.newBuilder().setHost(host).setDir(dir).build()

    private fun showStarter(server: FakeOrreryServer) {
        composeRule.setContent {
            PickerPanel(
                client = OrreryClient(server.baseUrl),
                onStarted = {},
                onClose = {},
                now = { NOW },
            )
        }
    }

    private fun submit(text: String) {
        composeRule.onNodeWithTag("picker-text").performTextInput(text)
        composeRule.onNodeWithTag("picker-text").performImeAction()
    }

    /**
     * Taps [tag] through its click action. A touch injected into the sheet's window does not reach the sheet's content
     * under Robolectric, so a tap inside the sheet is sent as the accessibility click that the same tap runs.
     */
    private fun tap(tag: String) {
        composeRule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)
    }

    private fun countTagged(tag: String): Int = composeRule.onAllNodesWithTag(tag).fetchSemanticsNodes().size

    /**
     * Whether the node tagged [tag] has a descendant that [matcher] names, read in the unmerged tree where each label
     * is its own node, so a row that merges its labels still answers for each of them.
     */
    private fun hasUnder(tag: String, matcher: SemanticsMatcher): Boolean =
        composeRule.onAllNodes(hasTestTag(tag) and hasAnyDescendant(matcher), useUnmergedTree = true)
            .fetchSemanticsNodes().isNotEmpty()

    private fun fieldText(tag: String): String =
        composeRule.onNodeWithTag(tag).fetchSemanticsNode().config[SemanticsProperties.EditableText].text

    @Test
    fun aHostsDroidStarterProposesNoFolderOnAHostHeard180SecondsBeforeNow() {
        FakeOrreryServer().use { server ->
            server.respond(
                HOST_STATUS_PATH,
                hostStatus(
                    "sextant",
                    hostEntry("halyard", reachable = true, heard = NOW - 180),
                    hostEntry("sextant", reachable = true, heard = NOW - 5),
                ),
            )
            server.respond(
                PROPOSE_PATH,
                ProposeResponse.newBuilder()
                    .addProposals(proposal("halyard", TIDEPOOL))
                    .addProposals(proposal("sextant", COMMONFRAME))
                    .build(),
            )
            showStarter(server)

            submit(PROMPT)
            composeRule.awaitUntil { countTagged("picker-proposal:0") == 1 }

            assertEquals(0, countTagged("picker-proposal:1"))
            assertTrue(hasUnder("picker-proposal:0", hasText(COMMONFRAME, substring = true)))
            assertEquals(COMMONFRAME, fieldText("start-dir"))
            tap("picker-host")
            composeRule.awaitUntil { countTagged("picker-host-option:sextant") == 1 }
            assertEquals(0, countTagged("picker-host-option:halyard"))
        }
    }

    @Test
    fun aHostsDroidStarterProposesNoFolderOnAHostThatIsNotReachable() {
        FakeOrreryServer().use { server ->
            server.respond(
                HOST_STATUS_PATH,
                hostStatus(
                    "halyard",
                    hostEntry("halyard", reachable = true, heard = NOW - 5),
                    hostEntry("brine", reachable = false, heard = NOW - 5),
                ),
            )
            server.respond(PROPOSE_PATH, ProposeResponse.newBuilder().addProposals(proposal("brine", KELP)).build())
            showStarter(server)

            submit(PROMPT)
            composeRule.awaitUntil { countTagged("picker-none") == 1 }

            composeRule.onNodeWithTag("picker-none").assertTextEquals(NONE_FIT)
            assertEquals(0, countTagged("picker-proposal:0"))
        }
    }

    @Test
    fun aHostsDroidStarterProposesAFolderOnAHostHeard5SecondsBeforeNow() {
        FakeOrreryServer().use { server ->
            server.respond(
                HOST_STATUS_PATH,
                hostStatus("halyard", hostEntry("halyard", reachable = true, heard = NOW - 5)),
            )
            server.respond(
                PROPOSE_PATH,
                ProposeResponse.newBuilder().addProposals(proposal("halyard", TIDEPOOL)).build(),
            )
            showStarter(server)

            submit(PROMPT)
            composeRule.awaitUntil { countTagged("picker-proposal:0") == 1 }

            assertTrue(hasUnder("picker-proposal:0", hasText(TIDEPOOL, substring = true)))
            assertEquals(TIDEPOOL, fieldText("start-dir"))
            tap("picker-host")
            composeRule.awaitUntil { countTagged("picker-host-option:halyard") == 1 }
        }
    }
}
