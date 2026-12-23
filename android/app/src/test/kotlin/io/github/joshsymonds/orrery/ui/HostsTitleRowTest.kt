package io.github.joshsymonds.orrery.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.Composable
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onNodeWithTag
import io.github.joshsymonds.orrery.mainThreadAndroidComposeRule
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

// Invented names throughout: the serving host and another host.
private const val SERVING = "atlas"
private const val OTHER = "zeus"

// A conversation's head names its host after its project, as "on" and the host, while no machine's band names it. The
// rows are drawn from invented values, so no server or clock is read: a row on two hosts names its own host, and a row on
// one host names the serving host.
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h800dp")
class HostsTitleRowTest {
    @get:Rule
    val composeRule = mainThreadAndroidComposeRule<ComponentActivity>()

    @Test
    fun aTerminalPanesTitleRowNamesItsHostOnTwoHosts() {
        setHead(host = OTHER)

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on $OTHER")
    }

    @Test
    fun aTerminalPanesTitleRowNamesItsHostOnOneHost() {
        setHead(host = SERVING)

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on $SERVING")
    }

    @Test
    fun aHeadlessSessionsTitleRowNamesItsHostOnTwoHosts() {
        setHead(host = OTHER)

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on $OTHER")
    }

    @Test
    fun aHeadlessSessionsTitleRowNamesItsHostOnOneHost() {
        setHead(host = SERVING)

        composeRule.onNodeWithTag("head-dir").assertTextEquals("tidepool · on $SERVING")
    }

    private fun show(content: @Composable () -> Unit) {
        composeRule.setContent(content)
    }

    private fun setHead(host: String) {
        show {
            Head(
                dir = "tidepool",
                host = host,
                title = "Tide table cache warm-up",
                context = null,
                note = "",
                fold = HeadFold.OPEN,
                onBack = {},
                onHide = {},
                onShow = {},
            )
        }
    }
}
