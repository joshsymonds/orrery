package io.github.joshsymonds.orrery.api

import com.connectrpc.ProtocolClientConfig
import com.connectrpc.ResponseMessage
import com.connectrpc.ServerOnlyStreamInterface
import com.connectrpc.extensions.GoogleJavaLiteProtobufStrategy
import com.connectrpc.impl.ProtocolClient
import com.connectrpc.okhttp.ConnectOkHttpClient
import com.connectrpc.protocols.NetworkProtocol
import com.google.protobuf.MessageLite
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintRecord
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsCommentRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsCommentResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsLanguageRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsLanguageResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsOfferRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsOfferResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsPictureRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsPictureResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsResolveStrayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.BlueprintsResolveStrayResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsBeginRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsBeginResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.DesignsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldAddToClusterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldAddToClusterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldBringBackRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldBringBackResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldClient
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldCreateDesignRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldCreateDesignResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldDraftRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldDraftResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldGetRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldGetResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldHandBackTitleRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldHandBackTitleResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldLookedRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldLookedResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldMoveClusterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldMoveClusterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldMoveRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldMoveResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldNameClusterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldNameClusterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldPutAwayRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldPutAwayResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldRecolourClusterRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldRecolourClusterResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldRenameRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldRenameResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeAcceptRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeAcceptResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeSkipRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldReorganizeSkipResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldSinceRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldSinceResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldTieRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldTieResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldUndoRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldUndoResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldUntieRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldUntieResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldWatchRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.FieldWatchResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.ProjectsClient
import io.github.joshsymonds.orrery.gen.orrery.v1.ProjectsListRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.ProjectsListResponse
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageClient
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageFieldTotalsRequest
import io.github.joshsymonds.orrery.gen.orrery.v1.UsageFieldTotalsResponse
import okhttp3.OkHttpClient
import java.io.ByteArrayInputStream
import java.io.File
import java.io.InputStream
import kotlin.time.Duration

/**
 * The Magnum fixtures the JVM tests load: the protobuf binary of each orrery.v1 fixture in testdata/magnum/binpb, each
 * decoded with its message's parseFrom, and the answer each Magnum call gives in the fake server. A unary fixture is
 * one message; a stream fixture is each event, framed by its length as the Go side writes it.
 */
internal object MagnumFixtures {
    /** The directory of the binary fixtures, as the build gives it: the absolute path of testdata/magnum/binpb. */
    private val directory = File(
        checkNotNull(System.getProperty("orrery.magnumBinpb")) { "orrery.magnumBinpb is not set by the build" },
    )

    /** One committed fixture: whether it is a stream, and the decoder for the messages its bytes hold. */
    private class Fixture(val stream: Boolean, val decode: (ByteArray) -> List<MessageLite>)

    private fun unary(parse: (ByteArray) -> MessageLite): Fixture = Fixture(stream = false) { listOf(parse(it)) }

    private fun stream(parseOne: (InputStream) -> MessageLite?): Fixture = Fixture(stream = true) { bytes ->
        val input = ByteArrayInputStream(bytes)
        generateSequence { parseOne(input) }.toList()
    }

    /** Every committed binary fixture, by file name, with the parser of the message it holds. */
    private val fixtures: Map<String, Fixture> = mapOf(
        "field_everyday.binpb" to unary(FieldGetResponse::parseFrom),
        "field_needs.binpb" to unary(FieldGetResponse::parseFrom),
        "field_in_flight.binpb" to unary(FieldGetResponse::parseFrom),
        "field_ready_proposal.binpb" to unary(FieldGetResponse::parseFrom),
        "field_scale.binpb" to unary(FieldGetResponse::parseFrom),
        "projects_list.binpb" to unary(ProjectsListResponse::parseFrom),
        "field_since.binpb" to unary(FieldSinceResponse::parseFrom),
        "field_looked.binpb" to unary(FieldLookedResponse::parseFrom),
        "field_move.binpb" to unary(FieldMoveResponse::parseFrom),
        "field_move_cluster.binpb" to unary(FieldMoveClusterResponse::parseFrom),
        "field_tie.binpb" to unary(FieldTieResponse::parseFrom),
        "field_untie.binpb" to unary(FieldUntieResponse::parseFrom),
        "field_rename.binpb" to unary(FieldRenameResponse::parseFrom),
        "field_hand_back_title.binpb" to unary(FieldHandBackTitleResponse::parseFrom),
        "field_name_cluster.binpb" to unary(FieldNameClusterResponse::parseFrom),
        "field_recolour_cluster.binpb" to unary(FieldRecolourClusterResponse::parseFrom),
        "field_add_to_cluster.binpb" to unary(FieldAddToClusterResponse::parseFrom),
        "field_draft.binpb" to unary(FieldDraftResponse::parseFrom),
        "field_create_design.binpb" to unary(FieldCreateDesignResponse::parseFrom),
        "field_put_away.binpb" to unary(FieldPutAwayResponse::parseFrom),
        "field_bring_back.binpb" to unary(FieldBringBackResponse::parseFrom),
        "field_reorganize_list.binpb" to unary(FieldReorganizeListResponse::parseFrom),
        "field_reorganize_accept.binpb" to unary(FieldReorganizeAcceptResponse::parseFrom),
        "field_reorganize_skip.binpb" to unary(FieldReorganizeSkipResponse::parseFrom),
        "field_undo.binpb" to unary(FieldUndoResponse::parseFrom),
        "field_watch_since.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "field_watch_needs.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "field_watch_hosts.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "field_watch_accounts_round9.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "field_watch_hosts_push.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "field_watch_host_capacity.binpb" to stream(FieldWatchResponse::parseDelimitedFrom),
        "blueprints_get.binpb" to unary(BlueprintsGetResponse::parseFrom),
        "blueprints_language.binpb" to unary(BlueprintsLanguageResponse::parseFrom),
        "blueprints_picture.binpb" to unary(BlueprintsPictureResponse::parseFrom),
        "blueprints_comment.binpb" to unary(BlueprintsCommentResponse::parseFrom),
        "blueprints_resolve_stray.binpb" to unary(BlueprintsResolveStrayResponse::parseFrom),
        "blueprints_offer.binpb" to unary(BlueprintsOfferResponse::parseFrom),
        "blueprint_record_accounts_round9.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_hosts_push.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_host_capacity.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_cf_planet.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_cf_flight.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_cf_moons.binpb" to unary(BlueprintRecord::parseFrom),
        "blueprint_record_sc_link.binpb" to unary(BlueprintRecord::parseFrom),
        "designs_begin.binpb" to unary(DesignsBeginResponse::parseFrom),
        "usage_field_totals.binpb" to unary(UsageFieldTotalsResponse::parseFrom),
    )

    /** The file names of the committed binary fixtures, as the directory holds them. */
    fun committedFiles(): Set<String> {
        val listed = checkNotNull(directory.listFiles()) { "$directory is not a directory" }
        return listed.filter { it.isFile && it.name.endsWith(".binpb") }.map { it.name }.toSet()
    }

    /** The file names that have a decoder: every committed fixture, and no other. */
    fun decodableFiles(): Set<String> = fixtures.keys

    /**
     * Loads the committed fixture [file] as the messages it holds: one for a unary fixture, one per event for a stream.
     */
    fun load(file: String): List<MessageLite> = fixture(file).decode(File(directory, file).readBytes())

    private fun fixture(file: String): Fixture = checkNotNull(fixtures[file]) { "$file has no decoder" }

    /** One Magnum call, the committed fixture that answers it, and how a client sends it and receives the answer. */
    class Call(
        val procedure: String,
        val fixture: String,
        val send: suspend MagnumClients.() -> List<MessageLite>,
    )

    /**
     * Every Magnum call that has a fixture answer: Projects.List, the Field calls, Blueprints, Designs.Begin and
     * Usage.FieldTotals.
     */
    val calls: List<Call> = listOf(
        Call("/orrery.v1.Projects/List", "projects_list.binpb") {
            listOf(projects.list(ProjectsListRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Get", "field_everyday.binpb") {
            listOf(field.get(FieldGetRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Watch", "field_watch_since.binpb") {
            events(field.watch(), FieldWatchRequest.getDefaultInstance())
        },
        Call("/orrery.v1.Field/Since", "field_since.binpb") {
            listOf(field.since(FieldSinceRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Looked", "field_looked.binpb") {
            listOf(field.looked(FieldLookedRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Move", "field_move.binpb") {
            listOf(field.move(FieldMoveRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/MoveCluster", "field_move_cluster.binpb") {
            listOf(field.moveCluster(FieldMoveClusterRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Tie", "field_tie.binpb") {
            listOf(field.tie(FieldTieRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Untie", "field_untie.binpb") {
            listOf(field.untie(FieldUntieRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Rename", "field_rename.binpb") {
            listOf(field.rename(FieldRenameRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/HandBackTitle", "field_hand_back_title.binpb") {
            listOf(field.handBackTitle(FieldHandBackTitleRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/NameCluster", "field_name_cluster.binpb") {
            listOf(field.nameCluster(FieldNameClusterRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/RecolourCluster", "field_recolour_cluster.binpb") {
            listOf(field.recolourCluster(FieldRecolourClusterRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/AddToCluster", "field_add_to_cluster.binpb") {
            listOf(field.addToCluster(FieldAddToClusterRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Draft", "field_draft.binpb") {
            listOf(field.draft(FieldDraftRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/CreateDesign", "field_create_design.binpb") {
            listOf(field.createDesign(FieldCreateDesignRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/PutAway", "field_put_away.binpb") {
            listOf(field.putAway(FieldPutAwayRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/BringBack", "field_bring_back.binpb") {
            listOf(field.bringBack(FieldBringBackRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/ReorganizeList", "field_reorganize_list.binpb") {
            listOf(field.reorganizeList(FieldReorganizeListRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/ReorganizeAccept", "field_reorganize_accept.binpb") {
            listOf(field.reorganizeAccept(FieldReorganizeAcceptRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/ReorganizeSkip", "field_reorganize_skip.binpb") {
            listOf(field.reorganizeSkip(FieldReorganizeSkipRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Field/Undo", "field_undo.binpb") {
            listOf(field.undo(FieldUndoRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/Get", "blueprints_get.binpb") {
            listOf(blueprints.get(BlueprintsGetRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/Language", "blueprints_language.binpb") {
            listOf(blueprints.language(BlueprintsLanguageRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/Picture", "blueprints_picture.binpb") {
            listOf(blueprints.picture(BlueprintsPictureRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/Comment", "blueprints_comment.binpb") {
            listOf(blueprints.comment(BlueprintsCommentRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/ResolveStray", "blueprints_resolve_stray.binpb") {
            listOf(blueprints.resolveStray(BlueprintsResolveStrayRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Blueprints/Offer", "blueprints_offer.binpb") {
            listOf(blueprints.offer(BlueprintsOfferRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Designs/Begin", "designs_begin.binpb") {
            listOf(designs.begin(DesignsBeginRequest.getDefaultInstance()).answered())
        },
        Call("/orrery.v1.Usage/FieldTotals", "usage_field_totals.binpb") {
            listOf(usage.fieldTotals(UsageFieldTotalsRequest.getDefaultInstance()).answered())
        },
    )

    /**
     * Answers each Magnum call on [server] with its fixture, as the fake answers any call: a unary call with its
     * message, and a stream with each of its events, ended cleanly.
     */
    fun answer(server: FakeOrreryServer) {
        for (call in calls) {
            val messages = load(call.fixture)
            if (fixture(call.fixture).stream) {
                server.route(call.procedure) { Reply.Stream(messages, StreamEnd.Clean) }
            } else {
                server.respond(call.procedure, messages.single())
            }
        }
    }
}

/** The generated clients of the Magnum services over one Connect client to [baseUrl], configured as OrreryClient's is. */
internal class MagnumClients(baseUrl: String) {
    private val protocol = ProtocolClient(
        ConnectOkHttpClient(OkHttpClient()),
        ProtocolClientConfig(
            baseUrl,
            GoogleJavaLiteProtobufStrategy(),
            NetworkProtocol.CONNECT,
            timeoutOracle = { Duration.INFINITE },
        ),
    )
    val projects = ProjectsClient(protocol)
    val field = FieldClient(protocol)
    val blueprints = BlueprintsClient(protocol)
    val designs = DesignsClient(protocol)
    val usage = UsageClient(protocol)
}

/** The message a unary call answered with, or the error it failed with. */
private fun <T> ResponseMessage<T>.answered(): T = when (this) {
    is ResponseMessage.Success -> message
    is ResponseMessage.Failure -> throw cause
}

/** Every event a server stream answers with: the stream is sent [request] and closed, then read to its end. */
private suspend fun <Req : Any, Resp : Any> events(
    stream: ServerOnlyStreamInterface<Req, Resp>,
    request: Req,
): List<Resp> {
    stream.sendAndClose(request).getOrThrow()
    val events = ArrayList<Resp>()
    for (event in stream.responseChannel()) events += event
    return events
}
