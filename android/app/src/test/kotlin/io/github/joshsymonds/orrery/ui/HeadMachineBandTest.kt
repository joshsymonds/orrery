package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import io.github.joshsymonds.orrery.api.ConversationContext
import io.github.joshsymonds.orrery.api.HostEntry
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val TITLE_TAG = "head-title"
private const val CONTEXT_TAG = "head-context"
private const val BAND_TAG = "machine-band"
private const val HOST = "vermissian"
private const val NOW = 1_700_000_000L

/**
 * The machine's band of the conversation's head, as round 8 draws it on touch (D7; audit 1 H6 and H7): led by the word
 * machine, then the host's four meters stacked in a four-column grid, drawn while the head is open; the host is named by
 * the band while it is drawn and after the project only while it is not. Round 8 put back the band 451d6a109 removed.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HeadMachineBandTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private val stats = listOf(
        HostStat("cpu", "12%", 12.0, "ok"),
        HostStat("ram", "30G", 94.0, "crit"),
        HostStat("disk", "49%", 49.0, "ok"),
        HostStat("net", "↓1M ↑298K", null, "ok"),
    )

    // A host that answers its status but was last heard three minutes before the clock, so it is offline.
    private val offline = presenceOf(
        listOf(HostEntry(name = HOST, loadPercent = 12.0, memoryPercent = 40.0, reachable = true, heard = NOW - 180)),
        HOST,
        NOW,
    )

    private fun setHead(
        fold: HeadFold = HeadFold.OPEN,
        machine: MachineView? = MachineView(HOST, stats, down = false),
        machineShown: Boolean = true,
        presence: HostPresence? = null,
    ) {
        composeRule.setContent {
            MaterialTheme {
                Head(
                    dir = "commonframe",
                    host = HOST,
                    title = "Merging main into a story-out client branch",
                    context = ConversationContext(tokens = 86_000, window = 1_000_000),
                    note = "",
                    fold = fold,
                    onBack = {},
                    onHide = {},
                    onShow = {},
                    machine = machine,
                    menu = HeadMenu(machineShown = machineShown, onToggleMachine = {}, onArchive = null),
                    presence = presence,
                    nowSeconds = NOW,
                )
            }
        }
    }

    @Test
    fun theContextSitsInTheTitleRow() {
        setHead()

        composeRule.onNode(hasTestTag(CONTEXT_TAG) and hasAnyAncestor(hasTestTag(TITLE_TAG))).assertIsDisplayed()
    }

    @Test
    fun theBareContextNamesItselfAndItsTokensForTheReader() {
        setHead()

        val words = listOf("context: 86k of a 1M window")
        composeRule.onNodeWithTag(CONTEXT_TAG)
            .assert(SemanticsMatcher.expectValue(SemanticsProperties.ContentDescription, words))
    }

    @Test
    fun theOpenHeadDrawsTheBandUnderTheTitleRowLedByTheWordMachine() {
        setHead()

        val title = composeRule.onNodeWithTag(TITLE_TAG).getUnclippedBoundsInRoot()
        val band = composeRule.onNodeWithTag(BAND_TAG).getUnclippedBoundsInRoot()
        assertTrue("the band starts below the title row", band.top >= title.bottom)
        composeRule.onNodeWithTag("machine-label", useUnmergedTree = true).assertTextEquals("MACHINE")
    }

    @Test
    fun theFourMetersStackTheirNameOverTheirValueOverTheirBarInTheGrid() {
        setHead()

        listOf("cpu", "ram", "disk", "net").forEach { label ->
            composeRule.onNode(hasTestTag("meter:$label") and hasAnyAncestor(hasTestTag(BAND_TAG)), useUnmergedTree = true)
                .assertIsDisplayed()
        }
        val machine = composeRule.onNodeWithTag("machine-label", useUnmergedTree = true).getUnclippedBoundsInRoot()
        val cpu = composeRule.onNodeWithTag("meter:cpu", useUnmergedTree = true).getUnclippedBoundsInRoot()
        val disk = composeRule.onNodeWithTag("meter:disk", useUnmergedTree = true).getUnclippedBoundsInRoot()
        val net = composeRule.onNodeWithTag("meter:net", useUnmergedTree = true).getUnclippedBoundsInRoot()
        assertTrue("the word and the first three meters share a row", cpu.top == machine.top && disk.top == machine.top)
        assertTrue("cpu stands right of the word", cpu.left >= machine.right)
        assertTrue("the fourth meter wraps to the next row of four", net.top >= disk.bottom)
        val bar = composeRule.onNodeWithTag("meter-bar:cpu", useUnmergedTree = true).getUnclippedBoundsInRoot()
        assertTrue("the bar sits under the name and value", bar.top > cpu.top)
        composeRule.onAllNodesWithTag("meter-bar:net", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun theBandDoesNotNameTheHostAndNeitherDoesTheTitleRowWhileItIsDrawn() {
        setHead()

        composeRule.onAllNodesWithTag("host-label", useUnmergedTree = true).assertCountEquals(0)
        composeRule.onNodeWithTag("head-dir").assertTextEquals("commonframe")
    }

    @Test
    fun aFoldedHeadDrawsNoBandAndNamesTheHostAfterTheProject() {
        setHead(fold = HeadFold.READING)

        composeRule.onNodeWithTag(CONTEXT_TAG).assertIsDisplayed()
        composeRule.onAllNodesWithTag(BAND_TAG).assertCountEquals(0)
        composeRule.onNodeWithTag("head-dir").assertTextEquals("commonframe · on $HOST")
    }

    @Test
    fun aHiddenMachineDrawsNoBandAndNamesTheHostAfterTheProject() {
        setHead(machineShown = false)

        composeRule.onAllNodesWithTag(BAND_TAG).assertCountEquals(0)
        composeRule.onNodeWithTag("head-dir").assertTextEquals("commonframe · on $HOST")
    }

    @Test
    fun noHostReadYetDrawsNoBandAndNamesTheHostAfterTheProject() {
        setHead(machine = null)

        composeRule.onAllNodesWithTag(BAND_TAG).assertCountEquals(0)
        composeRule.onNodeWithTag("head-dir").assertTextEquals("commonframe · on $HOST")
    }

    @Test
    fun aDownHostsBandNamesItUnreachableWithNoMetersEvenWithTheMachineHidden() {
        setHead(
            machine = MachineView(HOST, emptyList(), down = true, presence = offline, nowSeconds = NOW),
            machineShown = false,
            presence = offline,
        )

        composeRule.onNodeWithTag(BAND_TAG).assertIsDisplayed()
        composeRule.onNode(hasTestTag("machine-host") and hasAnyAncestor(hasTestTag(BAND_TAG)), useUnmergedTree = true)
            .assertIsDisplayed()
        composeRule.onNode(hasTestTag("host-offline") and hasAnyAncestor(hasTestTag(BAND_TAG)))
            .assertTextEquals("offline · last heard 3 min ago")
        composeRule.onAllNodesWithTag("meter:cpu", useUnmergedTree = true).assertCountEquals(0)
        composeRule.onNodeWithTag("head-dir").assertTextEquals("commonframe")
    }

    @Test
    fun machineOfTheServingHostIsItsStats() {
        // The serving host's own entry carries its stats; the status's top-level stats are not what its band draws.
        val served = listOf(HostStat("cpu", "99%", 99.0, "crit"))
        val hosts = listOf(HostEntry(HOST, loadPercent = 12.0, memoryPercent = 40.0, reachable = true, stats = stats))
        val live = presenceOf(hosts, HOST, NOW)
        assertEquals(
            MachineView(HOST, stats, down = false, presence = live, nowSeconds = NOW),
            machineOf(HOST, HOST, served, hosts, live, NOW),
        )
        assertEquals(
            MachineView(HOST, stats, down = false, presence = live, nowSeconds = NOW),
            machineOf("", HOST, served, hosts, live, NOW),
        )
    }

    @Test
    fun machineOfAnotherHostIsItsLoadAndMemoryWhileItAnswers() {
        val entryStats = listOf(HostStat("load", "13%", 13.0, "ok"), HostStat("memory", "41%", 41.0, "ok"))
        val hosts = listOf(
            HostEntry("atlas-7", loadPercent = 12.6, memoryPercent = 40.0, reachable = true, stats = entryStats),
        )
        val presence = presenceOf(hosts, "atlas-7", NOW)

        val machine = machineOf("atlas-7", HOST, stats, hosts, presence, NOW)

        assertEquals(
            MachineView("atlas-7", entryStats, down = false, presence = presence, nowSeconds = NOW),
            machine,
        )
    }

    @Test
    fun machineOfAnotherHostItCannotReadHasNoMeters() {
        val silent = listOf(HostEntry("atlas-7", loadPercent = 0.0, memoryPercent = 0.0, reachable = false))
        val gone = presenceOf(silent, "atlas-7", NOW)
        val unlisted = presenceOf(silent, "atlas-8", NOW)

        assertEquals(
            MachineView("atlas-7", emptyList(), down = true, presence = gone, nowSeconds = NOW),
            machineOf("atlas-7", HOST, stats, silent, gone, NOW),
        )
        assertEquals(
            MachineView("atlas-8", emptyList(), down = false, presence = unlisted, nowSeconds = NOW),
            machineOf("atlas-8", HOST, stats, silent, unlisted, NOW),
        )
    }

    @Test
    fun machineOfAnUnreadStatusIsNoneAndOfADownHostIsDown() {
        val live = presenceOf(emptyList(), HOST, NOW)
        val listed = listOf(HostEntry(name = HOST, loadPercent = 12.0, memoryPercent = 40.0, reachable = true))
        val flagged = presenceOf(listed, HOST, NOW, flagged = true)
        assertNull(machineOf(HOST, HOST, null, emptyList(), live, NOW))
        assertEquals(
            MachineView(HOST, emptyList(), down = true, presence = flagged, nowSeconds = NOW),
            machineOf(HOST, "", null, emptyList(), flagged, NOW),
        )
    }
}
