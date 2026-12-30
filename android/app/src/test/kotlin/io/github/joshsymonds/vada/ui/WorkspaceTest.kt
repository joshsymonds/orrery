package io.github.joshsymonds.vada.ui

import android.content.Context
import io.github.joshsymonds.vada.api.FakeVadaServer
import io.github.joshsymonds.vada.api.VadaClient
import io.github.joshsymonds.vada.gen.vada.v1.SharedTab
import io.github.joshsymonds.vada.gen.vada.v1.TabTarget
import io.github.joshsymonds.vada.gen.vada.v1.TabsSyncResponse
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.key
import androidx.compose.ui.test.*
import androidx.compose.ui.graphics.toArgb
import io.github.joshsymonds.vada.api.ConversationDelta
import androidx.compose.ui.semantics.SemanticsActions
import androidx.test.core.app.ApplicationProvider
import io.github.joshsymonds.vada.api.Pane
import io.github.joshsymonds.vada.mainThreadComposeRule
import io.github.joshsymonds.vada.push.KeptReplies
import io.github.joshsymonds.vada.ui.theme.VadaTheme
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w390dp-h800dp")
class WorkspaceTest {
    @get:Rule val rule = mainThreadComposeRule()
    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val first = Destination("one")
    private val second = Destination("two")

    private fun conversation(id: String, label: String, waiting: Boolean = false) = Pane(
        id, "host", "", 0, 0, "/work/vada", "codex", if (waiting) "waiting" else "idle",
        "", label, 0, 0, if (waiting) "Should we publish?" else "", "", headless = true, vadaId = id,
    )

    private fun rows(vararg panes: Pane) = TreeData(panes.toList(), emptySet(), "host")

    private fun open(): WorkspaceBook = WorkspaceBook(context, "server").apply {
        refresh(rows(conversation("one", "Review"), conversation("two", "Release", true)))
        select(first)
        select(second)
        select(first)
    }

    @Test fun newTabsUseTheBroadcastOrderWhileSyncAndRestartKeepTheSavedIndices() {
        val book = WorkspaceBook(context, "server")
        val indices = listOf(0, 2, 4, 1, 3, 6, 5, 7, 8, 9)
        val accents = listOf(
            "#fb8caa", "#64dcb6", "#bb98ff", "#ffbd72", "#79b9ff",
            "#b4e96a", "#ee8adc", "#51ddf6", "#ff8a65", "#ffe46c",
        )
        repeat(indices.size) { book.select(Destination(it.toString())) }
        assertEquals(indices, book.tabs.map { it.tint })
        val sent = book.projection()
        assertEquals(accents, sent.map { it.accent })
        book.receive(sent, TabsSyncResponse.newBuilder().addAllTabs(sent.reversed()).build())
        val restored = WorkspaceBook(context, "server")
        assertEquals(indices.reversed(), restored.tabs.map { it.tint })
        assertEquals(sent.reversed(), restored.projection())
        restored.close(restored.tabs.single { it.tint == 1 })
        restored.select(Destination("next"))
        assertEquals(1, restored.active?.tint)
    }

    @Test fun desktopOrderCopiesAndCloseSurviveRestartWithoutSharingDrafts() {
        val book = open()
        book.draft(first).change("private draft")
        val sent = book.projection()
        val copy = sent.first().toBuilder().setId("copy").setLabel("Second reader").build()
        val remote = listOf(sent.last(), copy, sent.first())
        val reply = TabsSyncResponse.newBuilder().addAllTabs(remote).build()
        book.receive(sent, reply)
        assertEquals(remote, book.projection())
        assertEquals("Second reader", book.tabs[1].title)
        assertEquals(first, book.selected)
        assertFalse(reply.toString().contains("private draft"))
        book.close(book.tabs[1])
        book.receive(remote, reply)
        val restored = WorkspaceBook(context, "server")
        assertEquals(sent.reversed(), restored.projection())
        val request = restored.request(restored.projection())
        assertEquals(remote, request.beforeList)
        assertEquals(sent.reversed(), request.afterList)
        assertEquals("private draft", restored.draft(first).text)
        restored.receive(restored.projection(), reply.toBuilder().clearTabs().addTabs(sent.last()).build())
        assertEquals(second, restored.selected)
    }

    @Test fun archiveRemovesCopiesAndOnlyTheMatchingSideOfASplitEvenAcrossARestart() {
        val book = open()
        val sent = book.projection()
        val split = sent.first().toBuilder().setPinned(true).addTargets(sent.last().getTargets(0)).build()
        val copy = sent.first().toBuilder().setId("copy").setPinned(true).build()
        val reply = TabsSyncResponse.newBuilder().addTabs(split).addTabs(copy).build()
        book.receive(sent, reply)
        book.draft(first).change("save me")
        book.archived(conversation("one", "Review"))
        assertEquals(second, book.selected)
        assertEquals("Release", book.active?.title)
        assertTrue(book.active!!.shared.pinned)
        assertEquals(listOf(split.getTargets(1)), book.tabs.single().shared.targetsList)
        book.receive(reply.tabsList, reply)
        val restored = WorkspaceBook(context, "server")
        assertEquals(second, restored.selected)
        assertEquals("save me", restored.draft(first).text)
        val unpin = restored.unpinBeforeClose(restored.projection())!!
        assertEquals(listOf(copy), unpin.beforeList)
        assertEquals(listOf(copy.toBuilder().setPinned(false).build()), unpin.afterList)
        val request = restored.request(restored.projection())
        assertEquals(reply.tabsList, request.beforeList)
        assertEquals(book.projection(), request.afterList)
    }

    @Test fun archiveFromInboxRespectsHostAndDurableIdentityWhenPaneNumbersAreReused() {
        val book = WorkspaceBook(context, "server")
        val pane = conversation("%1", "First").copy(headless = false, vadaId = "original")
        val other = pane.copy(host = "other", vadaId = "other-session")
        book.select(pane.destination)
        book.select(other.destination)
        book.select(null)
        book.refresh(rows(pane, other))
        book.archived(pane.copy(vadaId = "previous"))
        assertEquals(2, book.tabs.size)
        book.archived(pane)
        assertNull(book.selected)
        assertEquals(other.destination, book.tabs.single().target)
    }

    @Test fun archiveSwitchesToANeighborThenInboxAndKeepsTheCloseThroughALateSync() {
        val book = open()
        val sent = book.projection()
        book.archived(conversation("one", "Review"))
        assertEquals(second, book.selected)
        book.receive(sent, TabsSyncResponse.newBuilder().addAllTabs(sent).build())
        assertEquals(listOf(second), book.tabs.map { it.target })
        book.archived(conversation("two", "Release"))
        assertTrue(book.tabs.isEmpty())
        assertNull(book.selected)
        val restored = WorkspaceBook(context, "server")
        assertTrue(restored.tabs.isEmpty())
        assertEquals(sent, restored.request(emptyList()).beforeList)
    }

    @Test fun pickerShowsDesktopOrderAcrossTheWireWithLocalTabsAndLateRows() {
        FakeVadaServer().use { server ->
            val book = WorkspaceBook(context, server.baseUrl)
            val client = VadaClient(server.baseUrl)
            val panes = (1..21).map { conversation("session-$it", "Title $it") }
            val desktop = panes.take(10).map { pane ->
                SharedTab.newBuilder().setId("desktop-" + pane.id).setWindow("main").setAccent("#64dcb6")
                    .addTargets(TabTarget.newBuilder().setSession(pane.id)).build()
            }
            panes.drop(10).forEach { book.select(it.destination) }
            val sent = book.projection()
            val merged = desktop + sent
            val response = TabsSyncResponse.newBuilder().addAllTabs(merged).build()
            server.respond("/vada.v1.Tabs/Sync", response)
            book.receive(sent, client.syncTabs(book.request(sent)))
            assertEquals(merged, book.projection())
            assertEquals(0xff64dcb6.toInt(), book.tabs.first().color.toArgb())
            book.edits.tryReceive()
            book.disconnected()
            rule.setContent { VadaTheme { WorkspaceBar(book, book.selected, book::select) } }
            rule.onNodeWithContentDescription("Open tabs, 21").performClick()
            rule.onNodeWithText("Showing saved tabs. Retrying sync…").assertIsDisplayed()
            rule.runOnIdle {
                assertTrue(book.edits.tryReceive().isSuccess)
                book.receive(merged, response)
                book.refreshTitles(rows(panes.first()))
            }
            rule.onNodeWithText("Showing saved tabs. Retrying sync…").assertDoesNotExist()
            rule.onNodeWithText("Title 1").assertIsDisplayed()
            rule.runOnIdle { book.refresh(rows(*panes.reversed().toTypedArray())) }
            rule.onNodeWithText("Title 1").assertIsDisplayed()
            assertEquals(panes.map { it.label }, book.tabs.map { it.title })
            assertEquals(merged, WorkspaceBook(context, server.baseUrl).projection())
        }
    }

    @Test fun tabIndicatorsSeparateNewActivityStoppedAndWaiting() {
        val book = open()
        book.refresh(rows(conversation("one", "Review").copy(changed = 3L), conversation("two", "Release", true)))
        rule.setContent { VadaTheme { WorkspaceBar(book, book.selected, book::select) } }
        rule.onNodeWithContentDescription("Open tabs, 2").performClick()
        rule.onNodeWithContentDescription("Stopped · Unread activity", useUnmergedTree = true).assertExists()
        rule.onAllNodesWithContentDescription("Waiting for you", useUnmergedTree = true).assertCountEquals(2)
        rule.runOnIdle { book.refresh(rows(conversation("one", "Review").copy(state = "working", changed = 3L))) }
        rule.onNodeWithContentDescription("Unread activity", useUnmergedTree = true).assertExists()
        rule.runOnIdle { book.refresh(rows(conversation("one", "Review").copy(state = "working", changed = 3L, seen = 3L))) }
        rule.onNodeWithContentDescription("Unread activity", useUnmergedTree = true).assertDoesNotExist()
    }

    @Test fun restartRestoresOpenOrderSelectionColorDraftAndAnchorPerController() {
        val book = open()
        book.resize(1.2f)
        val place = ReadingPlace("reply:42", 23, "stream", 20)
        book.bookmark(first, place)
        book.draft(first).change("unfinished") { "answer-a" }
        book.draft(second).change("different")
        val again = WorkspaceBook(context, "server")
        assertEquals(listOf(first, second), again.tabs.map { it.target })
        assertEquals(2, again.tabs.map { it.color }.distinct().size)
        assertEquals(book.tabs, again.tabs)
        assertEquals(first, again.selected)
        assertEquals(1.2f, again.scale)
        assertEquals(place, again.place(first))
        assertEquals("unfinished", again.draft(first).text)
        assertEquals("answer-a", again.draft(first).observedPromptId)
        assertEquals("different", again.draft(second).text)
        assertEquals("", again.draft(second).observedPromptId)
        assertNull(again.place(second))
        val other = WorkspaceBook(context, "elsewhere")
        assertTrue(other.tabs.isEmpty())
        assertTrue(other.draft(first).text.isEmpty())
        again.close(first)
        assertEquals(second, again.selected)
        again.close(second)
        assertNull(WorkspaceBook(context, "server").selected)
        assertTrue(WorkspaceBook(context, "server").tabs.isEmpty())
    }

    @Test fun restoredNotificationReplyIsNotAppendedAgainAndSendingClearsIt() {
        val kept = KeptReplies(context)
        val from = KeptFor(kept, "host", "session", "one")
        kept.keep("host", "session", "one", "initial")
        val draft = open().draft(first)
        draft.joinKept(from, kept.kept("host", "session", "one"))
        draft.change("edited")
        val restored = WorkspaceBook(context, "server").draft(first)
        restored.joinKept(from, kept.kept("host", "session", "one"))
        assertEquals("edited", restored.text)
        restored.landed("edited", restored.heldNow())
        assertTrue(kept.kept("host", "session", "one").isEmpty())
        assertTrue(WorkspaceBook(context, "server").draft(first).text.isEmpty())
    }

    @Test fun waitingOmitsArchivedAndDeferredAndOpensTheQuestion() {
        val book = open()
        val pending = conversation("two", "Release", true)
        book.refresh(rows(pending, pending.copy(id = "closed", archived = true), pending.copy(id = "later", putOff = true)))
        rule.setContent { VadaTheme { WorkspaceBar(book, book.selected, book::select) } }
        rule.onNodeWithContentDescription("Waiting for you, 1").performClick()
        rule.onNodeWithText("Should we publish?", substring = true).performSemanticsAction(SemanticsActions.OnClick)
        rule.runOnIdle { assertEquals(second, book.selected) }
        rule.onNodeWithContentDescription("Open tabs, 2").performClick()
        rule.onNodeWithText("Review").performSemanticsAction(SemanticsActions.OnClick)
        rule.runOnIdle { assertEquals(first, book.selected) }
        rule.onNodeWithContentDescription("Open tabs, 2").performClick()
        rule.onNodeWithContentDescription("Close tab Review").performSemanticsAction(SemanticsActions.OnClick)
        rule.runOnIdle {
            assertEquals(second, book.selected)
            assertEquals(1, book.tabs.size)
            assertEquals(3, book.rows!!.panes.size)
        }
    }

    @Test fun switchingBackRestoresTheReadingAnchorEvenWhenMessagesWerePrepended() {
        val book = open()
        val history = ConversationHistory(first.key, null) { error("No older page") }
        history.accept(ConversationDelta("thread", 80, true, emptyList(), null))
        val messages = (1..80).map { ConvoEntry.Reply("Message $it") }
        var reopen = false
        rule.setContent {
            val target = book.selected
            val current = book.tabs.first { it.target == target }
            key(target) {
                CompositionLocalProvider(LocalWorkspace provides book, LocalOpenTab provides current) {
                    if (target == first) {
                        val entries = if (reopen) listOf(ConvoEntry.Reply("Earlier message")) + messages else messages
                        ConversationView(entries = entries, history = history)
                    }
                }
            }
        }
        rule.onNodeWithTag("conversation-list").performScrollToIndex(11)
        rule.onNodeWithText("Message 12").assertIsDisplayed()
        rule.runOnIdle { book.select(second) }
        rule.runOnIdle {
            assertEquals(entryKeys(messages)[11], book.place(first)?.key)
            reopen = true
            book.select(first)
        }
        rule.onNodeWithText("Message 12").assertIsDisplayed()
        rule.onNodeWithText("Message 11").assertIsNotDisplayed()
        rule.onNodeWithText("Message 80").assertIsNotDisplayed()
    }

    @Test fun swipeTraversesInOrderIncludingInbox() {
        val book = open()
        rule.setContent { VadaTheme { WorkspaceBar(book, book.selected, book::select) } }
        rule.onNodeWithTag("workspace-bar").performTouchInput { swipeLeft() }
        rule.runOnIdle { assertEquals(second, book.selected) }
        repeat(2) { rule.onNodeWithTag("workspace-bar").performTouchInput { swipeRight() } }
        rule.runOnIdle { assertNull(book.selected) }
    }

    @Test @Config(qualifiers = "w920dp-h650dp")
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun expandedWindowShowsDirectoryAndCanChangeSelectionWithoutASheet() {
        val book = open()
        rule.setContent { VadaTheme { WorkspaceBar(book, book.selected, book::select) } }
        rule.onAllNodesWithText("vada", useUnmergedTree = true).assertCountEquals(2)
        rule.onNodeWithText("Review").assertIsSelected()
        rule.onNodeWithText("Release").performClick()
        rule.runOnIdle { assertEquals(second, book.selected) }
        rule.onNodeWithText("Release").assertIsSelected()
    }

    @Test fun compactLimitsShowOneRowPerProviderIncludingIdleNodeSubscriptions() {
        val base = workspaceQuota()
        val (claude, codex) = base.rows
        fun source(provider: String, seat: String?, percent: Int): QuotaRow {
            val key = seat ?: "node"
            return codex.copy(
                identity = QuotaIdentity(provider, QuotaKeyKind.Source, key),
                sources = listOf(QuotaSource(key, "native", "studio", seat)),
                current = null, isDefault = null,
                windows = listOf(codex.windows.last().copy(percent = percent)),
            )
        }
        val other = claude.copy(identity = claude.identity.copy(key = "other"), current = false,
            isDefault = true, windows = emptyList())
        val quota = base.copy(rows = listOf(
            other, claude, source("codex", null, 99), codex,
            source("antigravity", "Claude and GPT models", 92),
            source("antigravity", "Gemini Models", 17), source("muse", null, 0),
        ))
        val groups = quota.providerLimits()
        assertEquals(listOf("claude", "codex", "antigravity", "muse"), groups.map { it.provider })
        assertTrue(groups.all { it.passed == null })
        assertEquals(417600L, groups.first().next)
        rule.setContent { VadaTheme { LimitStrip(quota, emptyList(), 0) {} } }
        for (text in listOf("Claude", "Codex", "Gemini", "17%", "Muse", "0%")) {
            rule.onNodeWithText(text).assertIsDisplayed()
        }
        rule.onNodeWithText("92%").assertDoesNotExist()
    }

    @Test fun compactLimitsUseTheNextReportedResetAndOpenDetails() {
        val quota = workspaceQuota()
        assertEquals(listOf(417600L, 5580L), quota.providerLimits().map { it.next })
        var opened = false
        rule.setContent { VadaTheme { LimitStrip(quota, emptyList(), 0) { opened = true } } }
        rule.onNodeWithText("4d 20h").assertIsDisplayed()
        rule.onNodeWithText("1h 33m").assertIsDisplayed()
        rule.onNodeWithTag(USAGE_BAND_TAG).performClick()
        rule.runOnIdle { assertTrue(opened) }
    }
}

internal fun workspaceQuota(): QuotaPresentation {
    fun period(name: String, percent: Int, seconds: Long?) = QuotaWindow(
        QuotaClaim(name, null), if (name == "7d_oi") "Fable" else name, if (name == "5h") 18000L else 604800L, percent, 32,
        seconds?.let { QuotaReset.Remaining(it) } ?: QuotaReset.Unknown, QuotaFreshness.Fresh, null, false,
    )
    fun row(provider: String, windows: List<QuotaWindow>) = QuotaRow(
        QuotaIdentity(provider, QuotaKeyKind.Account, provider), "Work", emptyList(), null, emptyList(),
        true, false, false, windows,
    )
    return QuotaPresentation(QuotaMode.Complete, revision = 1uL, rows = listOf(
        row("claude", listOf(period("7d", 32, 417600), period("7d_oi", 18, null))),
        row("codex", listOf(period("7d", 48, 334000), period("5h", 31, 5580))),
    ))
}
