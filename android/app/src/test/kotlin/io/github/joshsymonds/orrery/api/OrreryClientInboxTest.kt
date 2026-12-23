package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ArchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ArchiveResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UnarchiveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UnarchiveResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.HeadlessSession as HeadlessSessionProto
import io.github.joshsymonds.orrery.gen.orrery.v1.ListHeadlessResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Pane as PaneProto
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.Session as SessionProto
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class OrreryClientInboxTest {
    @Test
    fun panesCarryTheirOrreryId() {
        FakeOrreryServer().use { server ->
            server.respond(
                PANES_LIST,
                PanesListResponse.newBuilder()
                    .addPanes(PaneProto.newBuilder().setId("%3").setOrreryId("example-session"))
                    .addPanes(PaneProto.newBuilder().setId("%4"))
                    .build(),
            )

            assertEquals(
                listOf("example-session", ""),
                OrreryClient(server.baseUrl).panes().map { it.orreryId },
            )
        }
    }

    @Test
    fun headlessSessionsCarryTheirArchivedFlag() {
        FakeOrreryServer().use { server ->
            server.respond(
                HEADLESS_LIST,
                ListHeadlessResponse.newBuilder()
                    .addSessions(HeadlessSessionProto.newBuilder().setId("example-headless").setArchived(true))
                    .addSessions(HeadlessSessionProto.newBuilder().setId("example-other"))
                    .build(),
            )

            assertEquals(
                listOf(true, false),
                OrreryClient(server.baseUrl).headless().map { it.archived },
            )
        }
    }

    @Test
    fun archivedSessionsReturnsOnlyTheIdsOfArchivedSessions() {
        FakeOrreryServer().use { server ->
            server.respond(
                SESSIONS_LIST,
                ListResponse.newBuilder()
                    .addSessions(SessionProto.newBuilder().setId("example-a").setArchived(true))
                    .addSessions(SessionProto.newBuilder().setId("example-b").setArchived(false))
                    .addSessions(SessionProto.newBuilder().setId("example-c").setArchived(true))
                    .addSessions(SessionProto.newBuilder().setId("example-d"))
                    .build(),
            )

            assertEquals(setOf("example-a", "example-c"), OrreryClient(server.baseUrl).archivedSessions())
            assertConnectRequest(SESSIONS_LIST, server.requests.single())
        }
    }

    @Test
    fun archivedSessionsAbsentOnAnOldServerIsEmpty() {
        for (code in listOf(Code.UNAVAILABLE, Code.UNIMPLEMENTED, Code.NOT_FOUND)) {
            FakeOrreryServer().use { server ->
                server.fail(SESSIONS_LIST, code)

                assertEquals(emptySet<String>(), OrreryClient(server.baseUrl).archivedSessions())
            }
        }
    }

    @Test
    fun archivedSessionsThrowAnyOtherError() {
        FakeOrreryServer().use { server ->
            server.fail(SESSIONS_LIST, Code.INTERNAL_ERROR)
            val client = OrreryClient(server.baseUrl)

            assertThrows(OrreryCallException::class.java) { client.archivedSessions() }
        }
    }

    @Test
    fun archiveSendsTheKindAndIdAndLands() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_ARCHIVE, ArchiveResponse.getDefaultInstance())

            assertEquals(
                CallResult.Landed,
                OrreryClient(server.baseUrl).archive("headless", "example-headless"),
            )

            val request = server.requests.single()
            assertConnectRequest(CONTROL_ARCHIVE, request)
            val sent = ArchiveRequest.parseFrom(request.body)
            assertEquals("headless", sent.kind)
            assertEquals("example-headless", sent.id)
        }
    }

    @Test
    fun unarchiveSendsTheKindAndIdAndLands() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_UNARCHIVE, UnarchiveResponse.getDefaultInstance())

            assertEquals(
                CallResult.Landed,
                OrreryClient(server.baseUrl).unarchive("session", "example-session"),
            )

            val request = server.requests.single()
            assertConnectRequest(CONTROL_UNARCHIVE, request)
            val sent = UnarchiveRequest.parseFrom(request.body)
            assertEquals("session", sent.kind)
            assertEquals("example-session", sent.id)
        }
    }

    private fun assertConnectRequest(procedure: String, request: RecordedRequest) {
        assertEquals("POST", request.method)
        assertEquals(procedure, request.rawPath)
        assertEquals("application/proto", request.headers["content-type"])
        assertEquals("orrery-android", request.headers["x-orrery-client"])
    }

    private companion object {
        const val CONTROL_ARCHIVE = "/orrery.v1.Control/Archive"
        const val CONTROL_UNARCHIVE = "/orrery.v1.Control/Unarchive"
        const val PANES_LIST = "/orrery.v1.Panes/List"
        const val HEADLESS_LIST = "/orrery.v1.Sessions/ListHeadless"
        const val SESSIONS_LIST = "/orrery.v1.Sessions/List"
    }
}
