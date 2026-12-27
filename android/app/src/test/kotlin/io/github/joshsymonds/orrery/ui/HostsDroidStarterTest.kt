package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.StartRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.StartResponse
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
class HostsDroidStarterTest {
    @get:Rule val rule = mainThreadComposeRule()

    private fun tap(tag: String) = rule.onNodeWithTag(tag).performSemanticsAction(SemanticsActions.OnClick)
    private fun exists(tag: String) = rule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()

    @Test fun configuredDefaultSuggestsItsFoldersButLeavesHostOmitted() = startWithDefault(false)

    @Test fun choosingTheDefaultByNameStillSendsAnExplicitHost() = startWithDefault(true)

    private fun startWithDefault(explicit: Boolean) {
        FakeOrreryServer().use { server ->
            val start = "/orrery.v1.Control/Start"
            server.respond("/orrery.v1.Host/Status", HostStatusResponse.newBuilder().setHost("box").setDefaultHost("dock")
                .addHosts(HostEntry.newBuilder().setName("box").setReachable(true).addFolders("/local/tide"))
                .addHosts(HostEntry.newBuilder().setName("dock").setReachable(true).addFolders("/remote/tide")).build())
            server.respond(start, StartResponse.newBuilder().setId("new").build())
            var opened = ""
            rule.setContent { PickerPanel(OrreryClient(server.baseUrl), { opened = it }, {}) }
            rule.awaitUntil { rule.onAllNodesWithText("Default · dock").fetchSemanticsNodes().isNotEmpty() }
            if (explicit) {
                tap("picker-host")
                tap("picker-host-option:dock")
            }
            rule.onNodeWithTag("start-dir").performTextInput("tide")
            rule.awaitUntil { exists("folder-option:/remote/tide") }
            rule.onNodeWithTag("folder-option:/local/tide").assertDoesNotExist()
            tap("folder-option:/remote/tide")
            rule.onNodeWithTag("picker-text").performTextInput("Review")
            tap("start-submit")
            rule.awaitUntil { opened == "new" }
            val request = StartRequest.parseFrom(server.requests.single { it.rawPath == start }.body)
            assertEquals(if (explicit) "dock" else "", request.host)
            assertEquals("/remote/tide", request.dir)
        }
    }

    @Test fun unavailableDefaultNeedsRecoveryOrExplicitControllerChoice() {
        FakeOrreryServer().use { server ->
            val start = "/orrery.v1.Control/Start"
            server.respond("/orrery.v1.Host/Status", HostStatusResponse.newBuilder().setHost("box").setDefaultHost("dock")
                .addHosts(HostEntry.newBuilder().setName("box").setReachable(true))
                .addHosts(HostEntry.newBuilder().setName("dock").setReachable(false)).build())
            server.respond(start, StartResponse.newBuilder().setId("new").build())
            var opened = ""
            rule.setContent { PickerPanel(OrreryClient(server.baseUrl), { opened = it }, {}) }
            rule.awaitUntil { rule.onAllNodesWithText("Default · dock").fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithTag("start-dir").performTextInput("/work")
            rule.onNodeWithTag("picker-text").performTextInput("Review")
            rule.onNodeWithTag("start-submit").assertIsNotEnabled()
            rule.onNodeWithText("dock is unavailable. Retry or choose another machine.").assertExists()
            tap("picker-host")
            tap("picker-host-option:box")
            rule.onNodeWithTag("start-dir").performTextReplacement("/local")
            tap("start-submit")
            rule.awaitUntil { opened == "new" }
            assertEquals("box", StartRequest.parseFrom(server.requests.single { it.rawPath == start }.body).host)
        }
    }

    @Test fun machineSwitchCompletesLocallyAndSendsTheFirstPromptOnce() {
        FakeOrreryServer().use { server ->
            val status = "/orrery.v1.Host/Status"
            val start = "/orrery.v1.Control/Start"
            val path = "/work/Shared projects/Tidepool"
            val message = "Review this\nThen explain the tests"
            server.respond(status, HostStatusResponse.newBuilder().setHost("box")
                .addHosts(HostEntry.newBuilder().setName("box").setReachable(true).addFolders("/local/tide"))
                .addHosts(HostEntry.newBuilder().setName("dock").setReachable(true).addFolders(path))
                .build())
            server.respond(start, StartResponse.newBuilder().setId("new").build())
            var opened = ""
            rule.setContent { PickerPanel(OrreryClient(server.baseUrl), { opened = it }, {}) }
            rule.onNodeWithTag("start-dir").performTextInput("TIDE")
            rule.awaitUntil { exists("folder-option:/local/tide") }
            rule.onNodeWithTag("start-submit").assertIsNotEnabled()
            tap("picker-host")
            tap("picker-host-option:dock")
            rule.onNodeWithTag("start-dir").performTextReplacement("tide")
            rule.awaitUntil { exists("folder-option:$path") }
            rule.onNodeWithTag("folder-option:/local/tide").assertDoesNotExist()
            tap("folder-option:$path")
            rule.onNodeWithTag("picker-text").performTextInput(message)
            rule.onNodeWithTag("picker-text").performImeAction()
            rule.awaitUntil { opened == "new" }
            val request = StartRequest.parseFrom(server.requests.single { it.rawPath == start }.body)
            assertEquals("dock", request.host)
            assertEquals(path, request.dir)
            assertEquals(message, request.prompt)
            assertTrue(HostStatusRequest.parseFrom(server.requests.single { it.rawPath == status }.body).includeFolders)
            assertTrue(server.requests.none { it.rawPath.contains("Picker/") })
        }
    }

    @Test fun matchesKeepFullPathsAndPreferFolderNames() {
        val paths = listOf("/code/alpha/other", "/work/Alpha", "/work/other")
        assertEquals(listOf("/work/Alpha", "/code/alpha/other"), folderMatches(paths, "alpha"))
        assertEquals(paths, folderMatches(paths, ""))
        assertTrue(folderMatches(paths, "missing").isEmpty())
    }
}
