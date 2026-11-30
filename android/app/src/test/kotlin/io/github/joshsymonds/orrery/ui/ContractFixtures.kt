package io.github.joshsymonds.orrery.ui

import io.github.joshsymonds.orrery.gen.orrery.v1.Contract
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractVersion
import io.github.joshsymonds.orrery.gen.orrery.v1.ContractsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicContract
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicFailure
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicPremise
import io.github.joshsymonds.orrery.gen.orrery.v1.EpicRequirement

// The contract the tests that open a contract from a conversation or the inbox read: its id, and its Contracts.Get
// answer, a proposed contract with one requirement R1, a failure F1 and a premise P1.

/** The id of the contract the route tests open. Its epic has the same id. */
internal const val RECORD_ID = "synthetic-owner/synthetic-contract"

/** The time every version and change of the record was made, in unix seconds. */
internal const val ACCEPTED = 1_700_000_000L

private val REQUIREMENT_PROTO: EpicRequirement = EpicRequirement.newBuilder()
    .setId("R1")
    .setText("Synthetic requirement text")
    .setEvidence("Synthetic requirement evidence")
    .setKind("check")
    .build()

private fun epicContractProto(care: String): EpicContract = EpicContract.newBuilder()
    .setTitle("Synthetic contract title")
    .setIntent("Synthetic intent text.")
    .addFailures(
        EpicFailure.newBuilder().setId("F1").setText("Synthetic failure text").setRating(care).setResponse("Synthetic failure response"),
    )
    .setCare(care)
    .addPremises(EpicPremise.newBuilder().setId("P1").setText("Synthetic premise text").setIfWrong("Synthetic premise if wrong"))
    .setApproach("Synthetic approach text.")
    .setChecks("Synthetic checks text.")
    .build()

/** One version of the record's contract, at [care], stored at [ACCEPTED]. */
internal fun contractVersionProto(version: Long, care: String = "limited"): ContractVersion = ContractVersion.newBuilder()
    .setVersion(version)
    .setContract(epicContractProto(care))
    .addRequirements(REQUIREMENT_PROTO)
    .setWriter("synthetic writer")
    .setTime(ACCEPTED)
    .build()

/** The record Contracts.Get answers for [RECORD_ID]: its contract at [state], with its [versions] oldest first. */
internal fun contractRecordProto(state: String, versions: List<ContractVersion>): ContractsGetResponse {
    val newest = versions.last()
    return ContractsGetResponse.newBuilder()
        .setContract(
            Contract.newBuilder()
                .setId(RECORD_ID)
                .setTitle("Synthetic contract title")
                .setCare(newest.contract.care)
                .setState(state)
                .setVersion(newest.version)
                .setConversation("synthetic-session"),
        )
        .addAllVersions(versions)
        .build()
}
