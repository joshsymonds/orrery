package io.github.joshsymonds.orrery.api

import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationItem as Item
import io.github.joshsymonds.orrery.gen.orrery.v1.ConversationState as State
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.SessionsWatchConversationResponse
import io.github.joshsymonds.orrery.ui.applyDelta
import io.github.joshsymonds.orrery.ui.shownItems
import io.github.joshsymonds.orrery.ui.unread
import java.io.File
import java.net.Proxy
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeNotNull
import org.junit.Test

/** Android half of the disposable two-client journey. See android/role-journey.md. */
class RoleJourneyTest {
    private val output = File(System.getenv("ORRERY_TEST_ANDROID_OUTPUT") ?: "build/outputs/role-journey")
    private val held = output.resolve("held.json")
    private val lifted = output.resolve("lifted.json")

    private fun fixture(): Fixture {
        val url = System.getenv("ORRERY_TEST_URL")
        val repository = System.getenv("ORRERY_TEST_REPOSITORY_ID")
        assumeNotNull(url, repository)
        return Fixture(requireNotNull(url).trimEnd('/'), requireNotNull(repository))
    }

    @Test fun beforeElectron() {
        val fixture = fixture()
        output.mkdirs()
        lifted.delete()
        held.writeText(fixture.read(markRead = System.getenv("ORRERY_TEST_EARLY_ID") != null).toString(2))
    }

    @Test fun afterElectron() {
        val fixture = fixture()
        val before = JSONObject(held.readText())
        val after = fixture.read(expectUnread = System.getenv("ORRERY_TEST_EARLY_ID") != null)
        verify(before, after)
        assertEquals(fields(after), fields(fixture.read()))
        lifted.writeText(after.toString(2))
    }

    @Test fun detachOffline() {
        val fixture = fixture()
        val barrier = System.getenv("ORRERY_TEST_DETACH")
        assumeNotNull(barrier)
        val resumed = fixture.detach(requireNotNull(barrier), requireNotNull(System.getenv("ORRERY_TEST_EARLY_ID")))
        output.resolve("detached").writeText(resumed)
    }

    private class Fixture(private val url: String, private val repository: String) {
        init {
            require(url.matches(Regex("http://127[.]0[.]0[.]1:[0-9]+")))
            require(repository.isNotBlank())
        }

        private val device = object : ClientDevice {
            override val id = "android"
            override val name = "Android fixture"
            override fun nextDeviceSeq(): Long = error("Read-only fixture")
        }

        private fun client(): OrreryClient {
            val transport = OkHttpClient.Builder().proxy(Proxy.NO_PROXY).followRedirects(false).addInterceptor { chain ->
                chain.proceed(chain.request().newBuilder().header("Tailscale-User-Login", "owner@example.invalid").build())
            }
            return OrreryClient(url, device = device, transport = transport)
        }

        fun detach(barrier: String, id: String) = runBlocking {
            require(barrier.matches(Regex("http://127[.]0[.]0[.]1:[0-9]+")))
            val client = client()
            suspend fun read(after: Long) = flow { client.watchSession(id, after) { emit(it) } }.first()
            val joined = null.applyDelta(read(0))
            assertTrue(joined.seq > 0)
            assertEquals(repository, joined.pane?.repositoryId)
            assertEquals(6, joined.shownItems().size)
            assertTrue(joined.shownItems().last().text.contains("Lifted hold"))
            val request = Request.Builder().url(barrier).post(byteArrayOf().toRequestBody()).build()
            OkHttpClient.Builder().proxy(Proxy.NO_PROXY).followRedirects(false).build()
                .newCall(request).execute().use { assertEquals(204, it.code) }
            val delta = read(joined.seq)
            assertTrue(delta.reset)
            val detached = joined.applyDelta(delta)
            assertEquals(id, detached.transcript)
            assertEquals(System.getenv("ORRERY_TEST_REMOTE"), detached.pane?.repositoryId)
            assertEquals(joined.shownItems().take(2), detached.shownItems())
            assertEquals(System.getenv("ORRERY_TEST_EARLY_PROMPT"), detached.shownItems().first().promptId)
            val page = client.sessionOlder(id, detached.oldest)
            assertTrue(page.items.isEmpty() && !page.more)
            detached.transcript
        }

        fun read(markRead: Boolean = false, expectUnread: Boolean = false): JSONObject = runBlocking {
            val client = client()
            val rows = client.headless().filter { it.serviceRole == "shipper" }
            val target = rows.single { it.repositoryId == repository }
            val threads = JSONObject()
            for (row in rows) {
                check(row.repositoryId.isNotBlank() && !threads.has(row.repositoryId))
                check(row.id.isNotBlank() && row.roleStatus.isNotBlank())
                val snapshot = flow { client.watchSession(row.id, 0) { emit(it) } }.first()
                val watched = requireNotNull(snapshot.state?.pane)
                assertEquals(row.id, watched.id)
                assertEquals(row.repositoryId, watched.repositoryId)
                assertEquals("shipper", watched.serviceRole)
                assertEquals(row.roleStatus, watched.roleStatus)
                val history = JSONArray()
                for (item in snapshot.items.filter { it.kind == "prompt" || it.kind == "reply" }) {
                    history.put(JSONObject().put("kind", item.kind).put("text", item.text)
                        .put("client", item.client).put("promptId", item.promptId))
                }
                threads.put(row.repositoryId, JSONObject().put("id", row.id).put("status", row.roleStatus).put("history", history))
            }
            if (markRead || expectUnread) assertTrue(target.unread())
            if (markRead) {
                client.sessionSeen(target.id)
                val updated = client.headless().single { it.id == target.id }
                assertTrue(updated.seen >= target.newestReply && !updated.unread())
            }
            JSONObject().put("target", target.repositoryId).put("threads", threads)
        }
    }

    // Compare parsed snapshots without relying on JSON object key order.
    private fun fields(value: Any): Any = when (value) {
        is JSONObject -> value.keys().asSequence().associateWith { fields(value.get(it)) }
        is JSONArray -> (0 until value.length()).map { fields(value.get(it)) }
        else -> value
    }

    private fun verify(before: JSONObject, after: JSONObject) {
        val target = before.getString("target")
        assertEquals(target, after.getString("target"))
        val initial = before.getJSONObject("threads")
        val current = after.getJSONObject("threads")
        assertTrue("Missing independent Shipper", initial.length() >= 2)
        assertEquals(initial.keys().asSequence().toSet(), current.keys().asSequence().toSet())
        for (key in initial.keys().asSequence().toSet() - target) {
            assertEquals("Unrelated Shipper changed: $key", fields(initial.getJSONObject(key)), fields(current.getJSONObject(key)))
        }
        val a = initial.getJSONObject(target)
        val b = current.getJSONObject(target)
        assertEquals(a.getString("id"), b.getString("id"))
        assertNotEquals(a.getString("status"), b.getString("status"))
        val prior = a.getJSONArray("history")
        val history = b.getJSONArray("history")
        for (i in 0 until prior.length()) assertEquals(fields(prior.getJSONObject(i)), fields(history.getJSONObject(i)))
        val added = (prior.length() until history.length()).map(history::getJSONObject)
        assertEquals(listOf("prompt", "reply", "prompt", "reply"), added.map { it.getString("kind") })
        assertEquals("Why is publication held?", added[0].getString("text"))
        assertTrue(added[1].getString("text").contains("Wait for demo"))
        assertEquals("lift that one", added[2].getString("text"))
        assertTrue(added[3].getString("text").contains("Lifted hold list/demo"))
    }

    @Test fun loopbackControl() {
        FakeOrreryServer().use { server ->
            val fixture = Fixture(server.baseUrl, "left")
            fun serve(lifted: Boolean) {
                fun row(id: String, repository: String, status: String) = HeadlessSession.newBuilder()
                    .setId(id).setRepositoryId(repository).setRoleStatus(status).setServiceRole("shipper").build()
                val sessions = listOf(row("a", "left", if (lifted) "In review" else "Held"), row("b", "right", "Idle"))
                server.respond("/orrery.v1.Sessions/ListHeadless", ListHeadlessResponse.newBuilder()
                    .addAllSessions(sessions).build())
                server.route("/orrery.v1.Sessions/WatchConversation") { request ->
                    val id = SessionsWatchConversationRequest.parseFrom(request.body.drop(5).toByteArray()).id
                    val session = sessions.single { it.id == id }
                    val response = SessionsWatchConversationResponse.newBuilder().setReset(true)
                        .setState(State.newBuilder().setSession(session))
                    if (id == "a" && lifted) {
                        response.addItems(Item.newBuilder().setKind("prompt").setText("Why is publication held?"))
                        response.addItems(Item.newBuilder().setKind("reply").setText("Wait for demo"))
                        response.addItems(Item.newBuilder().setKind("prompt").setText("lift that one"))
                        response.addItems(Item.newBuilder().setKind("reply").setText("Lifted hold list/demo"))
                    }
                    Reply.Stream(listOf(response.build()), StreamEnd.Open)
                }
            }
            serve(false)
            val before = fixture.read()
            serve(true)
            val after = fixture.read()
            verify(before, after)
            assertEquals(fields(after), fields(fixture.read()))
            // A consistent reread alone cannot detect either omission.
            val truncated = JSONObject(after.toString())
            val history = truncated.getJSONObject("threads").getJSONObject("left").getJSONArray("history")
            repeat(2) { history.remove(0) }
            assertThrows(AssertionError::class.java) { verify(before, truncated) }

            for (snapshot in listOf(before, after)) snapshot.getJSONObject("threads").remove("right")
            assertThrows(AssertionError::class.java) { verify(before, after) }
            for (request in server.requests) {
                assertEquals("android", request.headers["x-orrery-device"])
                assertEquals("orrery-android", request.headers["x-orrery-client"])
                assertEquals("owner@example.invalid", request.headers["tailscale-user-login"])
            }
        }
    }
}
