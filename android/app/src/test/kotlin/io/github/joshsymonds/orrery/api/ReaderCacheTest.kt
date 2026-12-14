package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as Item
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.OlderRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.OlderResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.IOException

class ReaderCacheTest {
    @get:Rule val temp = TemporaryFolder()

    @Test
    fun onlyCompleteInboxesSurviveAColdStartAndOnlyForTheirController() {
        FakeOrreryServer().use { server ->
            val headless = "/orrery.v1.Sessions/ListHeadless"
            server.respond("/orrery.v1.Panes/List", PanesListResponse.newBuilder()
                .addPanes(PaneProto.newBuilder().setId("%3")).build())
            server.respond(headless, ListHeadlessResponse.newBuilder()
                .addSessions(HeadlessSession.newBuilder().setId("abc")).build())
            server.respond("/orrery.v1.Sessions/List", ListResponse.newBuilder().setSeq(42).build())
            fun client() = OrreryClient(server.baseUrl, cacheDir = temp.root)
            runBlocking { client().inboxRows() }
            server.fail(headless, Code.UNAVAILABLE, "offline")
            assertThrows(IOException::class.java) { runBlocking { client().inboxRows() } }
            val held = requireNotNull(client().cachedInbox())
            assertEquals("%3", held.panes.single().id)
            assertEquals("abc", held.headless.single().id)
            assertEquals(42L, held.sessions.seq)
            assertNull(OrreryClient("https://another.example", cacheDir = temp.root).cachedInbox())
            temp.root.walk().single { it.isFile }.writeBytes(byteArrayOf(5, 1))
            assertNull(client().cachedInbox())
        }
    }

    @Test
    fun coldPreviewReplacesOnResetAndAppendsOnResume() = runBlocking {
        FakeOrreryServer().use { server ->
            val path = "/orrery.v1.Sessions/WatchConversation"
            fun client() = OrreryClient(server.baseUrl, cacheDir = temp.root)
            suspend fun deliver(after: Long, text: String) {
                val response = SessionsWatchConversationResponse.newBuilder().setReset(after == 0L)
                    .setSeq(after + 1).addItems(Item.newBuilder().setKind("reply").setText(text)).build()
                server.route(path) { Reply.Stream(listOf(response), StreamEnd.Clean) }
                client().watchSession("abc", after) {}
            }
            deliver(0, "first")
            deliver(1, "second")
            assertEquals(listOf("first", "second"), client().preview("session:abc").map { it.text })
            deliver(0, "new")
            assertEquals("new", client().preview("session:abc").single().text)
        }
    }

    @Test
    fun panePagingUsesTheHostAndTranscriptOfTheWatch() {
        FakeOrreryServer().use { server ->
            val path = "/orrery.v1.Panes/Older"
            server.respond(path, OlderResponse.newBuilder().setOldest(42).setMore(true)
                .addItems(Item.newBuilder().setKind("reply").setText("older")).build())
            val page = OrreryClient(server.baseUrl).paneOlder("%3", "remote", "t", 67)
            val request = OlderRequest.parseFrom(server.requests.single { it.rawPath == path }.body)
            assertEquals(OlderRequest.newBuilder().setPane("%3").setHost("remote")
                .setTranscript("t").setBefore(67).setLimit(100).build(), request)
            assertEquals(42L, page.oldest)
            assertEquals("older", page.items.single().text)
        }
    }
}
