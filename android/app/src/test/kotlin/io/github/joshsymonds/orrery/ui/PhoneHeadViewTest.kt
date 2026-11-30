package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.material3.MaterialTheme
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.api.HostStat
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val HEAD_TAG = "head"
private const val TITLE_TAG = "head-title"
private const val MACHINE_TAG = "machine-band"
private const val MORE_TAG = "head-more"
private const val MENU_HIDE_TAG = "head-menu-hide"
private const val MENU_SHOW_TAG = "head-menu-show"
private const val MENU_MACHINE_TAG = "head-menu-machine"
private const val MENU_ARCHIVE_TAG = "head-menu-archive"

/**
 * The phone's head by its fold (round 8, D9; audit 1 H1, H2, H5, H13): open, the title row and the machine's band; folded,
 * the title row alone, with no line of asks or badges under it and no control of its own to show it again. More holds
 * Find, Hide or Show the machine, Archive when it is offered, and Hide the header while open or Show the header while
 * folded.
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PhoneHeadViewTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    private val machine = MachineView(
        host = "halyard",
        stats = listOf(
            HostStat("cpu", "12%", 12.0, "ok"),
            HostStat("ram", "18G", 56.0, "ok"),
            HostStat("disk", "49%", 49.0, "ok"),
            HostStat("net", "↓1M ↑298K", null, "ok"),
        ),
        down = false,
    )

    private var hides = 0
    private var shows = 0
    private var machineToggles = 0
    private var archives = 0

    private fun setHead(fold: HeadFold, machineShown: Boolean = true, archive: Boolean = false) {
        composeRule.setContent {
            MaterialTheme {
                Head(
                    dir = "tidepool",
                    host = "halyard",
                    title = "Tide table cache warm-up",
                    context = null,
                    note = "",
                    fold = fold,
                    onBack = {},
                    onHide = { hides++ },
                    onShow = { shows++ },
                    machine = machine,
                    menu = HeadMenu(
                        machineShown = machineShown,
                        onToggleMachine = { machineToggles++ },
                        onArchive = if (archive) ({ archives++ }) else null,
                    ),
                )
            }
        }
    }

    private fun stateIs(state: String) = SemanticsMatcher.expectValue(SemanticsProperties.StateDescription, state)

    // What the head draws under its title row, by tag: the machine's band, and whatever else lies under the row.
    private fun assertOnlyTheTitleRow() {
        composeRule.onNodeWithTag(TITLE_TAG).assertIsDisplayed()
        composeRule.onAllNodesWithTag(MACHINE_TAG).assertCountEquals(0)
        listOf("band", "band-goal", "band-hide", "compact-head", "compact-asking").forEach { gone ->
            composeRule.onAllNodesWithTag(gone, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    @Test
    fun openDrawsTheTitleRowAndTheMachinesBandAndNothingElse() {
        setHead(HeadFold.OPEN)

        composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("open"))
        composeRule.onNodeWithTag(TITLE_TAG).assertIsDisplayed()
        composeRule.onNodeWithTag(MACHINE_TAG).assertIsDisplayed()
        listOf("band", "band-goal", "compact-head").forEach { gone ->
            composeRule.onAllNodesWithTag(gone, useUnmergedTree = true).assertCountEquals(0)
        }
    }

    @Test
    fun readingIsTheTitleRowAlone() {
        setHead(HeadFold.READING)

        composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("reading"))
        assertOnlyTheTitleRow()
    }

    @Test
    fun hiddenIsTheTitleRowAlone() {
        setHead(HeadFold.HIDDEN)

        composeRule.onNodeWithTag(HEAD_TAG).assert(stateIs("hidden"))
        assertOnlyTheTitleRow()
    }

    @Test
    fun openMoreHoldsFindTheMachineAndHideTheHeaderInThatOrder() {
        setHead(HeadFold.OPEN)

        composeRule.onNodeWithTag(MORE_TAG).performClick()

        composeRule.onNodeWithTag("head-menu-find").assertTextEquals("Find")
        composeRule.onNodeWithTag(MENU_MACHINE_TAG).assertTextEquals("Hide the machine")
        composeRule.onNodeWithTag(MENU_HIDE_TAG).assertTextEquals("Hide the header")
        composeRule.onAllNodesWithTag(MENU_SHOW_TAG).assertCountEquals(0)
        composeRule.onAllNodesWithTag(MENU_ARCHIVE_TAG).assertCountEquals(0)
        val tops = listOf("head-menu-find", MENU_MACHINE_TAG, MENU_HIDE_TAG)
            .map { composeRule.onNodeWithTag(it).fetchSemanticsNode().boundsInRoot.top }
        assertEquals(tops.sorted(), tops)
    }

    @Test
    fun foldedMoreHoldsShowTheHeaderInPlaceOfHide() {
        setHead(HeadFold.READING)

        composeRule.onNodeWithTag(MORE_TAG).performClick()

        composeRule.onNodeWithTag(MENU_SHOW_TAG).assertTextEquals("Show the header")
        composeRule.onAllNodesWithTag(MENU_HIDE_TAG).assertCountEquals(0)
    }

    @Test
    fun hideTheHeaderCallsOnHideOnce() {
        setHead(HeadFold.OPEN)

        composeRule.onNodeWithTag(MORE_TAG).performClick()
        composeRule.onNodeWithTag(MENU_HIDE_TAG).performClick()

        assertEquals(1, hides)
        assertEquals(0, shows)
    }

    @Test
    fun showTheHeaderCallsOnShowOnce() {
        setHead(HeadFold.HIDDEN)

        composeRule.onNodeWithTag(MORE_TAG).performClick()
        composeRule.onNodeWithTag(MENU_SHOW_TAG).performClick()

        assertEquals(1, shows)
        assertEquals(0, hides)
    }

    @Test
    fun aHiddenMachineIsOfferedBackAndTheItemTogglesIt() {
        setHead(HeadFold.OPEN, machineShown = false)

        composeRule.onAllNodesWithTag(MACHINE_TAG).assertCountEquals(0)
        composeRule.onNodeWithTag(MORE_TAG).performClick()
        composeRule.onNodeWithTag(MENU_MACHINE_TAG).assertTextEquals("Show the machine")
        composeRule.onNodeWithTag(MENU_MACHINE_TAG).performClick()

        assertEquals(1, machineToggles)
    }

    @Test
    fun archiveIsOfferedWhenTheMenuHasOneAndCallsItOnce() {
        setHead(HeadFold.OPEN, archive = true)

        composeRule.onNodeWithTag(MORE_TAG).performClick()
        composeRule.onNodeWithTag(MENU_ARCHIVE_TAG).assertTextEquals("Archive")
        composeRule.onNodeWithTag(MENU_ARCHIVE_TAG).performClick()

        assertEquals(1, archives)
    }
}
