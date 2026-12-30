package io.github.joshsymonds.vada.ui

import android.content.Context
import io.github.joshsymonds.vada.gen.vada.v1.HeadlessSession
import io.github.joshsymonds.vada.gen.vada.v1.ConversationState
import io.github.joshsymonds.vada.gen.vada.v1.ConversationItem
import io.github.joshsymonds.vada.gen.vada.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.vada.gen.vada.v1.SchedulerHostStatus
import io.github.joshsymonds.vada.gen.vada.v1.PanesListResponse
import io.github.joshsymonds.vada.gen.vada.v1.ListHeadlessResponse
import io.github.joshsymonds.vada.awaitUntil
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.gen.vada.v1.HostEntry
import io.github.joshsymonds.vada.gen.vada.v1.HostStatusResponse
import android.graphics.Bitmap
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.background
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.vada.api.LlmAccount
import io.github.joshsymonds.vada.api.LlmAccounts
import io.github.joshsymonds.vada.api.LlmRoutes
import org.junit.Assert.assertEquals
import androidx.compose.ui.test.*
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.mainThreadComposeRule
import io.github.joshsymonds.vada.ui.theme.VadaTheme
import io.github.joshsymonds.vada.ui.theme.VadaTokens as T
import java.io.File
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** Render real Compose controls against synthetic data. Include the dialog window in sheet captures. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w390dp-h804dp-mdpi")
class WorkspaceCaptureTest {
    @get:Rule val rule = mainThreadComposeRule()
    @Test @Config(qualifiers = "w320dp-h640dp-mdpi") fun roleSmall() = roles("320", 1.3f)
    @Test @Config(qualifiers = "w360dp-h740dp-mdpi") fun roleMedium() = roles("360")
    @Test @Config(qualifiers = "w412dp-h840dp-mdpi") fun roleWide() = roles("412")
    @Test fun roleCompact() = roles("390")

    private fun roles(width: String, scale: Float = 1f) {
        FakeVadaServer().use { server ->
            val client = VadaClient(server.baseUrl)
            val book = WorkspaceBook(ApplicationProvider.getApplicationContext(), server.baseUrl)
            book.resize(scale)
            val state = PaneListState()
            fun row(id: String, dir: String, repo: String, label: String, role: String = "", status: String = "") =
                HeadlessSession.newBuilder().setId(id).setDir(dir).setRepositoryId(repo)
                    .setHost(if (repo == "two") "gnomon" else "vermissian")
                    .setLabel(label).setState("idle").setServiceRole(role).setRoleStatus(status)
            val first = "/home/user/Personal/vada"
            // The capture starts with the held project in view, even on the smallest screen.
            // Keep the idle project later in the alphabetical list so it needs a scroll.
            val second = "/home/user/Personal/zenith"
            val held = "Held · Wait for review (project, list/demo). Ask me to lift this hold when ready."
            val shipper = row("a", first, "one", "Service", "shipper", held).build()
            val fleet = row("s", "", "", "Service", "scheduler", "Fleet · 3 hosts")
            for ((name, policy) in listOf("Vermissian" to "Available", "Gnomon" to "Available", "Ultraviolet" to "Light work")) {
                fleet.addSchedulerHosts(SchedulerHostStatus.newBuilder().setName(name).setStatus(policy))
            }
            server.respond("/vada.v1.Panes/List", PanesListResponse.getDefaultInstance())
            server.respond("/vada.v1.Sessions/ListHeadless", ListHeadlessResponse.newBuilder()
                .addSessions(fleet).addSessions(shipper).addSessions(row("b", second, "two", "Service", "shipper", "Release queue idle"))
                .addSessions(row("c", first, "one", "Fleet scheduling"))
                .addSessions(row("d", second, "two", "Research tools")).build())
            val watch = server.live("/vada.v1.Sessions/WatchConversation")
            fun delta(seq: Long, status: String, dir: String = first) = SessionsWatchConversationResponse.newBuilder()
                .setTranscript("a").setSeq(seq).setState(ConversationState.newBuilder()
                    .setSession(shipper.toBuilder().setDir(dir).setRoleStatus(status)))
            var windowHeight by mutableStateOf(0)
            var selected by mutableStateOf<Destination?>(null)
            rule.setContent {
                VadaTheme {
                    Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                        Workspace(book, client, state, selected, { selected = it }, {}) {
                            val current = selected
                            if (current == null) PaneListScreen(client, { selected = it.destination }, {}, {}, state = state)
                            else Box(if (windowHeight > 0) Modifier.height(windowHeight.dp) else Modifier.fillMaxSize()) {
                                SessionScreen(current.id, client, onBack = { selected = null })
                            }
                        }
                    }
                }
            }
            fun button(tag: String) = rule.onNodeWithTag(tag).assertIsDisplayed().assertHasClickAction()
                .assertHeightIsAtLeast(T.Size.controlTouch)
            rule.awaitUntil { rule.onAllNodesWithTag("convo:session:a").fetchSemanticsNodes().isNotEmpty() }
            button("convo:session:s")
            button("convo:session:a")
            capture("roles-$width")
            rule.onNodeWithTag("shipper-held", useUnmergedTree = true).assertIsDisplayed()
            button("convo:session:a").performClick()
            watch.push(delta(1, held).addItems(ConversationItem.newBuilder().setKind("reply")
                .setText("Publication is held for review.")).build())
            fun expectStatus(status: String) {
                val header = hasAnyAncestor(hasTestTag("head")) and hasText(status)
                rule.awaitUntil { rule.onAllNodes(header).fetchSemanticsNodes().isNotEmpty() }
                rule.onNode(header).assertIsDisplayed()
            }
            expectStatus(held)
            watch.push(delta(2, "   ").build())
            expectStatus("Status unavailable")
            watch.push(delta(3, held).build())
            expectStatus(held)
            button("head-back")
            button("switch-repo")
            rule.onNodeWithTag("composer").assertIsDisplayed()
            rule.onNodeWithText("Publication is held for review.", substring = true, useUnmergedTree = true).assertIsDisplayed()
            capture("shipper-$width")
            val longPath = "/home/user/a/very/long/path/with/several/wrapping/segments/to/project"
            watch.push(delta(4, "In review", longPath).build())
            expectStatus("In review")
            rule.onNodeWithText(held).assertDoesNotExist()
            if (width == "390") {
                // The space left to SessionScreen after a landscape keyboard opens.
                rule.runOnIdle { windowHeight = 256 }
                button("head-back")
                button("switch-repo")
                expectStatus("In review")
                rule.onNodeWithText("Send").assertIsDisplayed().assertHeightIsAtLeast(T.Size.controlTouch)
                rule.runOnIdle { windowHeight = 120 }
                rule.onNodeWithText("Send").assertIsDisplayed().assertHeightIsAtLeast(T.Size.controlTouch)
                rule.onNodeWithTag("composer").assertIsDisplayed()
                rule.runOnIdle { windowHeight = 0 }
            }
            button("head-back").performClick()
            rule.awaitUntil { rule.onAllNodesWithTag("convo:session:s").fetchSemanticsNodes().isNotEmpty() }
            val policy = server.live("/vada.v1.Sessions/WatchConversation")
            button("convo:session:s").performClick()
            policy.push(SessionsWatchConversationResponse.newBuilder().setTranscript("s").setSeq(1)
                .setState(ConversationState.newBuilder().setSession(fleet)).build())
            rule.awaitUntil { rule.onAllNodesWithText("Entire fleet").fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText("Light work").assertIsDisplayed()
            rule.onNodeWithTag("composer").assertIsDisplayed()
            capture("scheduler-$width")
            button("head-back").performClick()
            rule.awaitUntil { rule.onAllNodesWithTag("convo:session:s").fetchSemanticsNodes().isNotEmpty() }
            rule.onNode(hasScrollToIndexAction() and hasAnyDescendant(hasTestTag("convo:session:s")))
                .performScrollToNode(hasTestTag("convo:session:b"))
            button("convo:session:b")
            rule.onNodeWithTag("shipper-idle", useUnmergedTree = true).assertIsDisplayed()
        }
    }

    private fun capture(name: String, dialog: Boolean = false) {
        rule.waitForIdle()
        val image = rule.runOnIdle {
            val views = android.view.inspector.WindowInspector.getGlobalWindowViews()
            val root = views.first()
            val bitmap = Bitmap.createBitmap(root.width, root.height, Bitmap.Config.ARGB_8888)
            val canvas = android.graphics.Canvas(bitmap)
            root.draw(canvas)
            if (dialog) views.last().draw(canvas)
            bitmap
        }
        val output = File("build/outputs/workspace/$name.png")
        output.parentFile.mkdirs()
        output.outputStream().use { check(image.compress(Bitmap.CompressFormat.PNG, 100, it)) }
    }
    @Test fun picker() {
        FakeVadaServer().use { server ->
            val folders = listOf("/home/josh/Personal/vada", "/home/josh/Work/vada", "/home/josh/Personal/vada-android")
            server.respond("/vada.v1.Host/Status", HostStatusResponse.newBuilder().setHost("vermissian")
                .addHosts(HostEntry.newBuilder().setName("vermissian").setReachable(true).addAllFolders(folders)).build())
            val client = VadaClient(server.baseUrl)
            rule.setContent { VadaTheme { PickerPanel(client, {}, {}) } }
            rule.onNodeWithTag("start-dir").performTextInput("vad")
            rule.awaitUntil { rule.onAllNodesWithTag("folder-option:${folders[0]}").fetchSemanticsNodes().isNotEmpty() }
            folders.take(2).forEach { path ->
                rule.onNodeWithTag("folder-option:$path").assertTextEquals("vada", path.substringBeforeLast('/'))
            }
            capture("picker", true)
        }
    }

    @Test fun phoneUsage() {
        val (claude, codex) = workspaceQuota().rows
        fun account(id: String, name: String, state: String) =
            LlmAccount(id, name, "anthropic", "max", "", 0, 880, state, "subscription")
        val accounts = LlmAccounts(listOf(
            account("one", "Personal", "active"), account("two", "Studio", "active"),
            account("three", "Research", "expired"), account("four", "Projects", "rejected"),
        ), "one", LlmRoutes("", emptyList(), emptyList()))
        val primary = claude.copy(storedAccountId = "one", current = false, isDefault = true,
            windows = listOf(codex.windows.last()) + claude.windows)
        val other = primary.copy(identity = primary.identity.copy(key = "studio"), storedAccountId = "two", isDefault = false)
        fun pool(provider: String, name: String) = codex.copy(
            identity = QuotaIdentity(provider, QuotaKeyKind.Source, provider), label = name,
            sources = listOf(QuotaSource(provider, "native", "vermissian", name)), storedAccountId = "one",
            current = null, isDefault = null,
        )
        val older = codex.copy(identity = codex.identity.copy(key = "old"), current = false,
            windows = listOf(codex.windows.last().copy(percent = 95, ageSeconds = 500)))
        val quota = workspaceQuota().copy(rows = listOf(
            primary, other, older, codex.copy(current = false), pool("antigravity", "Gemini Models"), pool("muse", "Muse Code"),
        ))
        val members = usageMembers(quota, accounts, emptyList())
        assertEquals(4, members.count { it.stored != null })
        check(members.filter { it.row?.identity?.kind == QuotaKeyKind.Source }.none { it.stored != null })
        var action = ""
        rule.setContent {
            var active by remember { mutableStateOf("") }
            VadaTheme {
                Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                    LimitStrip(quota, emptyList(), 1000, accounts) { active = it }
                    if (active.isNotEmpty()) UsageDrawer(
                        members, active, { active = it }, accounts.defaultAccount, accounts.accounts.map { it.id }.toSet(),
                        SpendTotals(47_430_000_000, 128_600_000_000, emptyList(), 0), 1000, null,
                        { active = "" }, {}, { action = "add" }, { action = "use ${it.id}" }, { action = "remove ${it.id}" },
                    )
                }
            }
        }
        rule.onNodeWithText("Claude 2").assertIsDisplayed()
        rule.onNodeWithContentDescription("Claude, 2 accounts passed their latest check").assertIsDisplayed()
        rule.onNodeWithText("Codex").assertIsDisplayed()
        capture("providers")
        rule.onNodeWithTag("usage-provider:codex").performClick()
        rule.onNodeWithTag("usage-tab:codex").assertIsSelected()
        rule.onNodeWithTag(quotaRowTag("sheet", codex.identity)).assertIsDisplayed()
        rule.onNodeWithTag(quotaRowTag("sheet", older.identity)).assertDoesNotExist()
        rule.onNodeWithText("Other readings (1)").performClick()
        rule.onNodeWithTag(quotaRowTag("sheet", older.identity)).assertIsDisplayed()
        rule.onNodeWithTag("usage-tab:claude").performClick()
        rule.onNodeWithText("Expired").assertIsDisplayed()
        rule.onNodeWithTag("stored/three/use").assertDoesNotExist()
        rule.onNodeWithTag("stored/four/use").assertDoesNotExist()
        capture("phone-accounts")
        rule.onNodeWithTag(quotaRowTag("sheet", other.identity) + "/use").performClick()
        rule.runOnIdle { assertEquals("use two", action) }
        rule.onNodeWithTag("stored/three/remove").performClick()
        rule.runOnIdle { assertEquals("remove three", action) }
        rule.onNodeWithTag("usage-add").performClick()
        rule.runOnIdle { assertEquals("add", action) }
    }

    @Test
    fun activity() {
        val check = ToolCall("a", "Bash", "just check", "Passed", false, 100, ended = 125)
        val fix = ToolCall("b", "Edit", "app/Reader.kt", "Done", false, 130, added = 12, removed = 4, ended = 133)
        val retry = ToolCall("c", "Bash", "just test", "Failed", true, 134, ended = 138)
        val running = ToolCall("d", "commandExecution", "/bin/sh -c 'just android-test'", null, false, 140)
        val entries = listOf(
            ConvoEntry.Prompt("How does the new reader look?"),
            ConvoEntry.Reply("I’ll check all three activity states."),
            ConvoEntry.Group(listOf(check), "Checking the build"),
            ConvoEntry.Group(listOf(fix, retry), "Updating the conversation reader"),
            ConvoEntry.Group(listOf(running), "Running the Android tests", live = true),
        )
        rule.setContent {
            VadaTheme {
                Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                    ConversationView(entries, now = { 147 })
                }
            }
        }
        rule.onNodeWithText("just android-test", useUnmergedTree = true).assertIsDisplayed()
        capture("activity")
    }

    private fun show(name: String, sheet: String = "") {
        val context: Context = ApplicationProvider.getApplicationContext()
        val book = WorkspaceBook(context, "capture")
        val panes = listOf("Linux desktop improvements","Fleet performance","Household voice assistant","Android navigation").mapIndexed { i,title ->
            Pane("session$i","gnomon","",0,0,if(i == 2) "/work/mentat" else "/work/vada","codex",
                if (i == 1 || i == 2) "waiting" else "idle","", title,0,0,
                if (i == 1) "Run the wider benchmark on Gnomon?" else "Use the kitchen speaker for the test?", "",headless = true)
        }
        book.refresh(TreeData(panes,emptySet(),"gnomon"))
        panes.forEach { book.select(it.destination) }
        book.select(panes[0].destination)
        if (name == "large") book.resize(1.4f)
        val client = VadaClient("http://127.0.0.1:1")
        val quota = workspaceQuota()
        val account = LlmAccount("work", "Work", "claude", "max", "", 0)
        val entries = listOf(ConvoEntry.Prompt("What should we bring to Android?"), ConvoEntry.Reply("Keep your place when you switch conversations. Show the next reset for each provider, even when only weekly usage is available."))
        rule.setContent {
            VadaTheme {
                val density = LocalDensity.current
                CompositionLocalProvider(LocalDensity provides Density(density.density, density.fontScale * book.scale)) {
                    Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                        Column(Modifier.fillMaxSize()) {
                            LimitStrip(quota, emptyList(), 0) {}
                            CompositionLocalProvider(LocalOpenTab provides book.tabs.first()) {
                                HeadTitleRow("vada", panes.first().label, null, "", {}, {}, false, {}, emptyList(), "gnomon")
                            }
                            Box(Modifier.weight(1f)) { ConversationView(entries) }
                            DockBox(book.draft(panes.first().destination),client,"session0","gnomon",hint = "Message vada")
                            WorkspaceBar(book,book.selected,book::select)
                        }
                        if (sheet == "usage") SnapshotQuotaViews.Sheet(
                            quota, emptyMap(), {}, {}, {}, spend = SpendTotals(17_000_000_000, 86_000_000_000, emptyList(), 0),
                        )
                        if (sheet == "confirm") UsageConfirmSheet(account, null, {}, {})
                    }
                }
            }
        }
        if (sheet == "tabs" || sheet == "waiting") {
            rule.onNodeWithContentDescription(if (sheet == "tabs") "Open tabs, 4" else "Waiting for you, 2").performClick()
            rule.onNodeWithText(if (sheet == "tabs") "Open tabs" else "Waiting for you").assertExists()
            capture(name, true)
        } else capture(name)
    }
    @Test @Config(qualifiers = "w320dp-h640dp-mdpi") fun narrow() = show("narrow")
    @Test fun conversation() = show("conversation")
    @Test fun large() = show("large")
    @Test fun tabs() = show("tabs","tabs")
    @Test fun waiting() = show("waiting","waiting")
    @Test fun confirm() = show("confirm", "confirm")
    @Test fun usage() = show("usage","usage")
    @Test @Config(qualifiers = "w964dp-h650dp-mdpi") fun wide() = show("wide")
}
