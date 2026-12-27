package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.mainThreadComposeRule
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w400dp-h1200dp")
class HostsDroidOfflineStarterTest {
    @get:Rule val rule = mainThreadComposeRule()

    private fun tap(tag: String) = rule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)

    @Test fun machineMenuExcludesSilentAndUnreachableHostsAndKeepsProjectPlacement() {
        FakeOrreryServer().use { server ->
            fun host(name: String, heard: Long, online: Boolean) = HostEntry.newBuilder()
                .setName(name).setReachable(online).setHeard(heard).addFolders("/$name")
            server.respond("/orrery.v1.Host/Status", HostStatusResponse.newBuilder().setHost("box")
                .addHosts(host("box", 995L, true)).addHosts(host("offline", 999L, false))
                .addHosts(host("silent", 820L, true)).addHosts(host("dock", 995L, true)).build())
            rule.setContent {
                PickerPanel(OrreryClient(server.baseUrl), {}, {}, startIn = "/offline", startHost = "offline", now = { 1000L })
            }
            rule.awaitUntil { rule.onAllNodesWithText("offline is unavailable. Retry or choose another machine.").fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithTag("picker-text").performTextInput("review")
            rule.onNodeWithTag("start-submit").assertIsNotEnabled()
            tap("picker-host")
            rule.onNodeWithTag("picker-host-option:box").assertExists()
            rule.onNodeWithTag("picker-host-option:silent").assertDoesNotExist()
            rule.onNodeWithTag("picker-host-option:offline").assertDoesNotExist()
            tap("picker-host-option:dock")
            rule.onNodeWithTag("start-dir").performTextInput("/dock/unlisted/nested")
            rule.onNodeWithTag("start-submit").assertIsEnabled()
        }
    }
}
