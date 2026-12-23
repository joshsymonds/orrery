package io.github.joshsymonds.orrery.ui

import android.content.Context
import io.github.joshsymonds.orrery.awaitUntil
import io.github.joshsymonds.orrery.api.FakeOrreryServer
import io.github.joshsymonds.orrery.gen.orrery.v1.HostEntry
import io.github.joshsymonds.orrery.gen.orrery.v1.HostStatusResponse
import android.graphics.Bitmap
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.background
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Density
import io.github.joshsymonds.orrery.api.LlmAccount
import io.github.joshsymonds.orrery.api.LlmAccounts
import io.github.joshsymonds.orrery.api.LlmRoutes
import org.junit.Assert.assertEquals
import androidx.compose.ui.test.*
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.mainThreadComposeRule
import io.github.joshsymonds.orrery.ui.theme.OrreryTheme
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens as T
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
        FakeOrreryServer().use { server ->
            val folders = listOf("/home/josh/Personal/orrery", "/home/josh/Work/orrery", "/home/josh/Personal/orrery-android")
            server.respond("/orrery.v1.Host/Status", HostStatusResponse.newBuilder().setHost("vermissian")
                .addHosts(HostEntry.newBuilder().setName("vermissian").setReachable(true).addAllFolders(folders)).build())
            val client = OrreryClient(server.baseUrl)
            rule.setContent { OrreryTheme { PickerPanel(client, {}, {}) } }
            rule.onNodeWithTag("start-dir").performTextInput("orr")
            rule.awaitUntil { rule.onAllNodesWithTag("folder-option:${folders[0]}").fetchSemanticsNodes().isNotEmpty() }
            folders.take(2).forEach { path ->
                rule.onNodeWithTag("folder-option:$path").assertTextEquals("orrery", path.substringBeforeLast('/'))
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
        val quota = workspaceQuota().copy(rows = listOf(
            primary, other, codex, pool("antigravity", "Gemini Models"), pool("muse", "Muse Code"),
        ))
        val members = usageMembers(quota, accounts, emptyList())
        assertEquals(4, members.count { it.stored != null })
        check(members.filter { it.row?.identity?.kind == QuotaKeyKind.Source }.none { it.stored != null })
        var action = ""
        rule.setContent {
            var active by remember { mutableStateOf("") }
            OrreryTheme {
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
        capture("providers")
        rule.onNodeWithTag("usage-provider:codex").performClick()
        rule.onNodeWithTag("usage-tab:codex").assertIsSelected()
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
            OrreryTheme {
                Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                    ConversationView(entries, work = TranscriptWork(now = { 147 }))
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
            Pane("session$i","gnomon","",0,0,if(i == 2) "/work/mentat" else "/work/orrery","codex",
                if (i == 1 || i == 2) "waiting" else "idle","", title,0,0,
                if (i == 1) "Run the wider benchmark on Gnomon?" else "Use the kitchen speaker for the test?", "",headless = true)
        }
        book.refresh(TreeData(panes,emptySet(),emptyList(),emptyMap(),emptyList(),"gnomon"))
        panes.forEach { book.select(it.destination) }
        book.select(panes[0].destination)
        if (name == "large") book.resize(1.4f)
        val client = OrreryClient("http://127.0.0.1:1")
        val quota = workspaceQuota()
        val account = LlmAccount("work", "Work", "claude", "max", "", 0)
        val entries = listOf(ConvoEntry.Prompt("What should we bring to Android?"), ConvoEntry.Reply("Keep your place when you switch conversations. Show the next reset for each provider, even when only weekly usage is available."))
        rule.setContent {
            OrreryTheme {
                val density = LocalDensity.current
                CompositionLocalProvider(LocalDensity provides Density(density.density, density.fontScale * book.scale)) {
                    Box(Modifier.fillMaxSize().background(T.Surface.page)) {
                        Column(Modifier.fillMaxSize()) {
                            LimitStrip(quota, emptyList(), 0) {}
                            CompositionLocalProvider(LocalOpenTab provides book.tabs.first()) {
                                HeadTitleRow("orrery", panes.first().label, null, "", {}, {}, false, {}, emptyList(), "gnomon")
                            }
                            Box(Modifier.weight(1f)) { ConversationView(entries) }
                            DockBox(book.draft(panes.first().destination),client,"session0","gnomon",hint = "Message orrery")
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
