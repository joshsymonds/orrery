package io.github.joshsymonds.orrery.ui

import androidx.compose.foundation.layout.RowScope
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertHasNoClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertTextEquals
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

private const val BACK_TAG = "title-back"
private const val ACTION_TAG = "synthetic-action"
private val CRUMBS = listOf(Crumb("orrery"), Crumb("slug"))

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TitleRowTest {
    @get:Rule
    val composeRule = mainThreadComposeRule()

    @Test
    fun backCallsOnBackOnce() {
        var backs = 0
        setRow(crumbs = CRUMBS, onBack = { backs++ })

        composeRule.onNodeWithTag(BACK_TAG).performClick()

        assertEquals(1, backs)
    }

    @Test
    fun earlierCrumbCallsItsOnGo() {
        var orreryGoes = 0
        var slugGoes = 0
        setRow(crumbs = listOf(Crumb("orrery", onGo = { orreryGoes++ }), Crumb("slug", onGo = { slugGoes++ })))

        composeRule.onNodeWithTag("crumb:0").performClick()

        assertEquals(1, orreryGoes)
        assertEquals(0, slugGoes)
    }

    @Test
    fun lastCrumbHasNoClickAction() {
        setRow(crumbs = listOf(Crumb("orrery", onGo = {}), Crumb("slug", onGo = {})))

        composeRule.onNodeWithTag("crumb:1").assertHasNoClickAction()
    }

    @Test
    fun crumbsReadOrreryThenSlugWithAnArrowBetween() {
        setRow(crumbs = CRUMBS)

        composeRule.onNodeWithTag("crumb:0").assertTextEquals("orrery")
        composeRule.onNodeWithTag("crumb:1").assertTextEquals("slug")
        val first = composeRule.onNodeWithTag("crumb:0").fetchSemanticsNode().boundsInRoot
        val arrow = composeRule.onNodeWithText("›").fetchSemanticsNode().boundsInRoot
        val second = composeRule.onNodeWithTag("crumb:1").fetchSemanticsNode().boundsInRoot
        assertTrue(first.right <= arrow.left && arrow.right <= second.left)
    }

    @Test
    fun actionsShowInTheRow() {
        setRow(crumbs = CRUMBS, actions = { Text("synthetic action", modifier = Modifier.testTag(ACTION_TAG)) })

        composeRule.onNodeWithTag(ACTION_TAG).assertIsDisplayed()
    }

    private fun setRow(
        crumbs: List<Crumb>,
        onBack: () -> Unit = {},
        actions: @Composable RowScope.() -> Unit = {},
    ) {
        composeRule.setContent {
            MaterialTheme {
                TitleRow(
                    crumbs = crumbs,
                    onBack = onBack,
                    actions = actions,
                )
            }
        }
    }
}
