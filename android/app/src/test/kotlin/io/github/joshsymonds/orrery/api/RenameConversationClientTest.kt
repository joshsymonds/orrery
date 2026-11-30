package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesRenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.PanesRenameResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.RenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.RenameResponse
import org.junit.Assert.assertEquals
import org.junit.Test

class RenameConversationClientTest {
    @Test
    fun renamePaneSendsPanesRenameWithThePaneHostAndTitleAndLands() {
        FakeOrreryServer().use { server ->
            server.respond(PANES_RENAME, PanesRenameResponse.getDefaultInstance())

            val result = OrreryClient(server.baseUrl).renamePane(host = HOST, pane = PANE_ID, title = TITLE)

            assertEquals(StepCallResult.Landed, result)
            val request = server.requests.single()
            assertConnectRequest(PANES_RENAME, request)
            val sent = PanesRenameRequest.parseFrom(request.body)
            assertEquals(PANE_ID, sent.pane)
            assertEquals(HOST, sent.host)
            assertEquals(TITLE, sent.title)
        }
    }

    @Test
    fun renameSessionSendsControlRenameWithTheIdAndTitleAndLands() {
        FakeOrreryServer().use { server ->
            server.respond(CONTROL_RENAME, RenameResponse.getDefaultInstance())

            val result = OrreryClient(server.baseUrl).renameSession(id = SESSION_ID, title = TITLE)

            assertEquals(StepCallResult.Landed, result)
            val request = server.requests.single()
            assertConnectRequest(CONTROL_RENAME, request)
            val sent = RenameRequest.parseFrom(request.body)
            assertEquals(SESSION_ID, sent.id)
            assertEquals(TITLE, sent.title)
        }
    }

    @Test
    fun aPaneRenameAnsweredWithAnErrorComesBackAsARefusalWithItsReason() {
        FakeOrreryServer().use { server ->
            server.fail(PANES_RENAME, Code.FAILED_PRECONDITION, "pane is gone")

            val result = OrreryClient(server.baseUrl).renamePane(host = HOST, pane = PANE_ID, title = TITLE)

            assertEquals(StepCallResult.Refused("pane is gone"), result)
        }
    }

    @Test
    fun aSessionRenameAnsweredWithAnErrorComesBackAsARefusalWithItsReason() {
        FakeOrreryServer().use { server ->
            server.fail(CONTROL_RENAME, Code.NOT_FOUND, "no such session")

            val result = OrreryClient(server.baseUrl).renameSession(id = SESSION_ID, title = TITLE)

            assertEquals(StepCallResult.Refused("no such session"), result)
        }
    }

    private fun assertConnectRequest(procedure: String, request: RecordedRequest) {
        assertEquals("POST", request.method)
        assertEquals(procedure, request.rawPath)
        assertEquals("application/proto", request.headers["content-type"])
        assertEquals("orrery-android", request.headers["x-orrery-client"])
    }

    private companion object {
        const val HOST = "example-host"
        const val PANE_ID = "%1"
        const val SESSION_ID = "0123456789abcdef0123456789abcdef"
        const val TITLE = "Renamed conversation"
        const val PANES_RENAME = "/orrery.v1.Panes/Rename"
        const val CONTROL_RENAME = "/orrery.v1.Control/Rename"
    }
}
