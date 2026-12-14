package io.github.joshsymonds.orrery.api

import com.connectrpc.Code
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofRecord
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProofsGetResponse
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class OrreryClientProofsTest {
    @Test
    fun scopedProofPages() {
        FakeOrreryServer().use { server ->
            val path = "/orrery.v1.Proofs/Get"
            val client = OrreryClient(server.baseUrl)
            val query = ProofsGetRequest.newBuilder()
                .setVersion(1)
                .setContract(ProofRecord.Agreement.newBuilder().setContract("a").setVersion(3).setPlan(4))
                .setRequirement("R1").setSnapshot("s").setPageSize(2).setContinuation("cursor").build()
            val page = ProofsGetResponse.newBuilder()
                .setVersion(1).setSnapshot("s").setContinuation("next")
                .addRecords(ProofRecord.newBuilder().setId("obs")).build()
            server.respond(path, page)
            val result = client.proofs(query)
            assertEquals(page, result)

            server.fail(path, Code.PERMISSION_DENIED, "private")
            val detail = query.toBuilder().clearContinuation().setRecordId(result.getRecords(0).id).build()
            val error = assertThrows(OrreryCallException::class.java) { client.proofs(detail) }
            assertEquals(Code.PERMISSION_DENIED, error.code)
            assertEquals(listOf(query, detail), server.requests.map { request ->
                assertEquals("POST", request.method)
                assertEquals(path, request.rawPath)
                assertEquals("application/proto", request.headers["content-type"])
                assertEquals("orrery-android", request.headers["x-orrery-client"])
                ProofsGetRequest.parseFrom(request.body)
            })
        }
    }
}
