package io.github.joshsymonds.orrery.ui

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.EnterExitState
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.Transition
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.SemanticsPropertyKey
import androidx.compose.ui.semantics.SemanticsPropertyReceiver
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.api.ContractCallResult
import io.github.joshsymonds.orrery.api.ContractRecordRow
import io.github.joshsymonds.orrery.api.ContractRequirementWorkRow
import io.github.joshsymonds.orrery.api.ContractRow
import io.github.joshsymonds.orrery.api.DesignQuestionRow
import io.github.joshsymonds.orrery.api.DesignRecordRow
import io.github.joshsymonds.orrery.api.DesignRow
import io.github.joshsymonds.orrery.api.EpicDetail
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.api.Pane
import io.github.joshsymonds.orrery.api.StepRow
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.foldFadeSpec
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import io.github.joshsymonds.orrery.ui.theme.riseFadeSpec
import io.github.joshsymonds.orrery.ui.theme.riseSpec
import io.github.joshsymonds.orrery.ui.theme.spec
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * What the round 8 phone sheet is open on: a [Thing], a design, contract or epic opened from a work link, or [All], the
 * list of every design's block and the loose epics that "+N" opens. Its [key] is the link's key, or [WORK_ALL] for All,
 * the value the work links light when that list is open.
 */
internal sealed interface SheetSubject {
    val key: String

    /** A design, contract or epic the sheet is open on, opened from [link] in the conversation's title row. */
    data class Thing(val link: WorkLink) : SheetSubject {
        override val key: String get() = link.key
    }

    /** The list round 8 opens from "+N": every design's block and the loose epics under them. */
    data object All : SheetSubject {
        override val key: String get() = WORK_ALL
    }
}

/** The kind word the phone sheet's head draws before the thing's name, as round 8's recordPage draws "working on". */
internal const val SHEET_KIND_WORDS = "working on"

/**
 * The content of the round 8 phone sheet's head, as round 8's recordPage draws it on touch: the [face] of the work link it
 * hangs from (the design's dots for a design and for a contract or epic reached through one, an epic's rim, a contract's
 * doc; null for All, which draws the design icon), the [faceKey] and [faceId] of the thing that face names, the [up] short
 * name of the design the thing belongs to (or null), the thing's [name] in bold after the kind word, and the [pills] of
 * the second line, empty for none.
 */
internal data class SheetHead(
    val face: WorkFace?,
    val faceKey: String,
    val faceId: String,
    val up: String?,
    val name: String,
    val pills: List<HeldPill>,
)

/**
 * One chip of the band under a contract's head (round 8, contract.js contractBand on touch): a contract of its design,
 * its [name] and the short [words] of its stand in their [tone], whether it is the [current] one, the [rim] of its epic
 * once it has one, and the [link] a tap shows.
 */
internal data class ContractChip(
    val link: WorkLink,
    val name: String,
    val words: String,
    val tone: WordTone,
    val current: Boolean,
    val rim: EpicMarkModel?,
)

/** The band under a contract's head: its design's contracts as chips, in start order. */
internal const val SHEET_CHIPS_TAG = "sheet-chips"

/** The phone sheet's root node: the test tag, and the pose its node carries as [SheetPoseKey]. */
internal const val PHONE_SHEET_TAG = "phone-sheet"

/** The head row of the phone sheet: the face, the kind word, the up link, the name and the state words. */
internal const val SHEET_HEAD_TAG = "sheet-head"

/** The kind word of the phone sheet's head: "working on", in round 8's head row. */
internal const val SHEET_KIND_TAG = "sheet-kind"

/** The up link of the phone sheet's head: the design the thing belongs to, when it has one. */
internal const val SHEET_UP_TAG = "sheet-up"

/** The thing's name in bold on the phone sheet's head. */
internal const val SHEET_NAME_TAG = "sheet-name"

/** The second line of the phone sheet's head: the pills of where the thing stands, drawn only when it has any. */
internal const val SHEET_STATE_TAG = "sheet-state"

/** The prefix of one pill of the head's second line; each is tagged with the prefix and its place on the line. */
internal const val SHEET_PILL_TAG_PREFIX = "sheet-pill:"

/** The close control at the end of the phone sheet's head, which dismisses the sheet. */
internal const val SHEET_CLOSE_TAG = "sheet-close"

/** The prefix of a phone sheet body's test tag; each body is tagged with the prefix and its subject's key. */
internal const val SHEET_BODY_TAG_PREFIX = "sheet-body:"

/**
 * The band of the phone sheet: the bracket's band that the sheet sits directly under, which carries [SheetFadeKey].
 */
internal const val SHEET_BAND_TAG = "sheet-band"

/** The spine of the phone sheet: the bracket's band as it runs down the sheet's left side. */
internal const val SHEET_SPINE_TAG = "sheet-spine"

/** The foot of the phone sheet: the bracket's band as it runs under the sheet. */
internal const val SHEET_FOOT_TAG = "sheet-foot"

/**
 * The pose of the round 8 phone sheet as it moves: its vertical [scaleY], its [offsetY] from its rest place, and its
 * [alpha]. The sheet's node carries the current pose as [SheetPoseKey].
 */
internal data class SheetPose(val scaleY: Float, val offsetY: Dp, val alpha: Float) {
    companion object {
        /** Where round 8's sheet rests on touch: full height, in its place, and fully opaque. */
        val REST = SheetPose(1f, 0.dp, 1f)

        /** Where round 8's sheet folds when it leaves: 0.15 of its height, lifted by one rise distance, and transparent. */
        val FOLDED = SheetPose(0.15f, -OrreryTokens.Motion.Distance.rise, 0f)
    }
}

/** Semantics key: the [SheetPose] the phone sheet's node is at now, read by tests from the sheet's node. */
internal val SheetPoseKey = SemanticsPropertyKey<SheetPose>("SheetPose")

/** Semantics key: the alpha the phone sheet's band and each of its bodies are at now, read by tests from them. */
internal val SheetFadeKey = SemanticsPropertyKey<Float>("SheetFade")

/**
 * The [SheetPose] a phone sheet node carries, set as [SheetPoseKey]. It is write-only, as every semantics property is
 * in Compose: a test reads the key from the node's configuration.
 */
internal var SemanticsPropertyReceiver.sheetPose: SheetPose
    get() = throw UnsupportedOperationException("sheetPose is write-only; read SheetPoseKey from the node")
    set(value) {
        this[SheetPoseKey] = value
    }

/**
 * The alpha a phone sheet's band or body carries, set as [SheetFadeKey]. It is write-only, as every semantics property
 * is in Compose: a test reads the key from the node's configuration.
 */
internal var SemanticsPropertyReceiver.sheetFade: Float
    get() = throw UnsupportedOperationException("sheetFade is write-only; read SheetFadeKey from the node")
    set(value) {
        this[SheetFadeKey] = value
    }

/** The head's inset from the sides of the sheet, as the conversation's title row insets its own. */
private val HEAD_INSET: Dp = OrreryTokens.Space.twelve + OrreryTokens.Space.two

/**
 * The phone sheet round 8 draws over the chat on touch: nothing while no sheet has been open, otherwise the bracket that
 * begins at the lit name in the title. Under the head, the band of the raised ground runs the full width, [OrreryTokens.Space.eight]
 * tall; below it, the sheet is the column on the side's ground, rounded at its left corners and tagged [PHONE_SHEET_TAG],
 * with the bracket's spine down its left side and its foot under it, each [OrreryTokens.Space.eight] across. The sheet
 * carries its pose, and its head row holds the face, the kind word, the [SheetHead.up] link (which [onUp] opens) when the
 * thing has one,
 * the name, and the close control at its right end, over the state line when the head has one. The [body] of the subject
 * fills the rest of the sheet. The close control and the back gesture call [onClose] while the sheet is open.
 *
 * [view] is what the sheet is open on, null while it is closed. Opening holds the sheet at [SheetPose.FOLDED] for
 * [OrreryTokens.Motion.Delay.rise], then unfolds it to [SheetPose.REST] over [Move.RISE], its opacity solid 30% of the way
 * through, and fades the band and the bracket in over [Move.STATE]. Closing folds the sheet back into the band over
 * [Move.FOLD], its opacity solid until 70% of the way through, and fades the band and the bracket out over [Move.LEAVE];
 * the sheet leaves the composition only once the fold is done. A switch of subject keeps the sheet and its band at rest:
 * the old body fades out over [Move.LEAVE] and the new one in over [Move.STATE], where it stands. With [animated] false,
 * which is the system's animator duration scale at 0, each of these is a plain swap to the state after. [onDrawn] is told
 * whether the sheet is drawn, which stays true while a close folds it away, so a host can keep what the sheet covers out of
 * the composition until it has gone.
 */
@Composable
internal fun PhoneSheet(
    view: SheetView?,
    animated: Boolean,
    onClose: () -> Unit,
    onUp: (WorkLink) -> Unit,
    modifier: Modifier = Modifier,
    onDrawn: (Boolean) -> Unit = {},
    onChip: (WorkLink) -> Unit = onUp,
    body: @Composable (SheetSubject) -> Unit,
) {
    val open = view != null
    // The view the sheet was last open on, which it draws while a close folds it away.
    val hold = remember { SheetHold() }
    if (view != null) hold.view = view
    // The unfold runs from folded (0) to rest (1), and the fade of the band and the bracket with it. The sheet's opacity
    // runs on its own clock, the sheet's alpha, which the pose carries. All start folded, so the first open unfolds.
    val unfoldAnim = remember { Animatable(0f) }
    val fadeAnim = remember { Animatable(0f) }
    val alphaAnim = remember { Animatable(0f) }
    // Whether the sheet is drawn: a close keeps it until it has folded away.
    var present by remember { mutableStateOf(open) }
    BackHandler(enabled = open, onBack = onClose)
    LaunchedEffect(open, animated) {
        if (!animated) return@LaunchedEffect
        if (open) {
            present = true
            launch { fadeAnim.animateTo(1f, Move.STATE.spec(animated)) }
            launch { alphaAnim.animateTo(1f, riseFadeSpec()) }
            unfoldAnim.animateTo(1f, riseSpec(animated))
        } else if (present) {
            coroutineScope {
                launch { fadeAnim.animateTo(0f, Move.LEAVE.spec(animated)) }
                launch { alphaAnim.animateTo(0f, foldFadeSpec()) }
                unfoldAnim.animateTo(0f, Move.FOLD.spec(animated))
            }
            present = false
        }
    }
    // Drawn while it is open, and while a close with animations on has not yet folded it away.
    val drawn = hold.view != null && (open || (animated && present))
    SideEffect { onDrawn(drawn) }
    val shown = hold.view ?: return
    // With animations off a close removes the sheet at once; with them on it stays until it has folded away.
    if (!drawn) return
    // Read here, so each frame of the motion draws the values the sheet is at; with animations off, the target itself.
    val progress = if (animated) unfoldAnim.value else if (open) 1f else 0f
    val fading = if (animated) fadeAnim.value else if (open) 1f else 0f
    val opacity = if (animated) alphaAnim.value else if (open) 1f else 0f
    val pose = poseAt(progress, opacity)
    val head = shown.head
    val upClick: (() -> Unit)? = shown.up?.let { link -> { onUp(link) } }
    Column(modifier = modifier) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(OrreryTokens.Space.eight)
                .graphicsLayer { alpha = fading }
                .background(OrreryTokens.Surface.raised)
                .testTag(SHEET_BAND_TAG)
                .semantics { sheetFade = fading },
        ) {}
        Row(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                // The bracket's ground, which shows at the sheet's rounded corners, fades with the band.
                .drawBehind { drawRect(OrreryTokens.Surface.raised, alpha = fading) },
        ) {
            Box(
                modifier = Modifier
                    .fillMaxHeight()
                    .width(OrreryTokens.Space.eight)
                    .testTag(SHEET_SPINE_TAG),
            ) {}
            // The node the sheet's semantics read is laid out where the sheet rests; the column in it is drawn at the pose.
            Box(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxHeight()
                    .testTag(PHONE_SHEET_TAG)
                    .semantics { sheetPose = pose },
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .graphicsLayer {
                            scaleY = pose.scaleY
                            translationY = pose.offsetY.toPx()
                            alpha = pose.alpha
                            transformOrigin = TransformOrigin(0.5f, 0f)
                        }
                        .background(
                            OrreryTokens.Surface.side,
                            RoundedCornerShape(topStart = OrreryTokens.Radius.three, bottomStart = OrreryTokens.Radius.three),
                        ),
                ) {
                    SheetHeadRows(head, upClick, onClose)
                    if (shown.chips.isNotEmpty()) SheetChips(shown.chips, onChip)
                    if (animated) {
                        AnimatedContent(
                            targetState = shown.subject,
                            modifier = Modifier.weight(1f).fillMaxWidth(),
                            contentKey = { it.key },
                            transitionSpec = { EnterTransition.None togetherWith ExitTransition.None },
                            label = "sheet-body",
                        ) { current ->
                            val bodyFade = sheetBodyFade(transition)
                            SheetBodyBox(current, bodyFade, Modifier.fillMaxSize(), body)
                        }
                    } else {
                        SheetBodyBox(shown.subject, 1f, Modifier.weight(1f).fillMaxWidth(), body)
                    }
                }
            }
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(OrreryTokens.Space.eight)
                .graphicsLayer { alpha = fading }
                .background(OrreryTokens.Surface.raised)
                .testTag(SHEET_FOOT_TAG),
        ) {}
    }
}

/** The view a phone sheet was last open on, which it keeps drawing while a close folds it away. */
private class SheetHold {
    var view: SheetView? = null
}

// The pose the sheet is at [progress] along its unfold, at [opacity]: folded at 0, at rest at 1, and between the two as it
// moves. The opacity is the sheet's own, which follows the clock and not the unfold's progress.
private fun poseAt(progress: Float, opacity: Float): SheetPose {
    val folded = SheetPose.FOLDED
    val rest = SheetPose.REST
    return SheetPose(
        scaleY = folded.scaleY + (rest.scaleY - folded.scaleY) * progress,
        offsetY = folded.offsetY + (rest.offsetY - folded.offsetY) * progress,
        alpha = opacity,
    )
}

// The alpha of a body within its content's own [transition]: it fades in over Move.STATE as it enters, and out over
// Move.LEAVE as it leaves. AnimatedContent keeps a leaving body until this fade has finished.
@Composable
private fun sheetBodyFade(transition: Transition<EnterExitState>): Float {
    val fade by transition.animateFloat(
        transitionSpec = {
            if (EnterExitState.PreEnter isTransitioningTo EnterExitState.Visible) {
                Move.STATE.spec(animated = true)
            } else {
                Move.LEAVE.spec(animated = true)
            }
        },
        label = "sheet-body-fade",
    ) { state -> if (state == EnterExitState.Visible) 1f else 0f }
    return fade
}

// A phone sheet body's box, drawn at [fade] and tagged with its subject's key, which it carries as its sheetFade.
@Composable
private fun SheetBodyBox(
    subject: SheetSubject,
    fade: Float,
    modifier: Modifier,
    body: @Composable (SheetSubject) -> Unit,
) {
    Box(
        modifier = modifier
            .graphicsLayer { alpha = fade }
            .testTag(SHEET_BODY_TAG_PREFIX + subject.key)
            .semantics { sheetFade = fade },
    ) {
        body(subject)
    }
}

// The head of the sheet, as round 8's recordPage draws it on touch (components.css .rechead): its first line is the face of
// the link it hangs from and the kind word in the label face, set off by a hairline on its right; the design it belongs to
// as a link in the link colour and a slash in ink 4 when it has one; its name in bold; and the X at the right. Its second
// line is its pills, wrapping. A hairline runs under the whole head.
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SheetHeadRows(head: SheetHead, upClick: (() -> Unit)?, onClose: () -> Unit) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .drawBehind {
                val edge = OrreryTokens.Size.hairline.toPx()
                drawLine(OrreryTokens.Line.soft, Offset(0f, size.height - edge / 2), Offset(size.width, size.height - edge / 2), edge)
            }
            .padding(start = HEAD_INSET, end = HEAD_INSET, top = OrreryTokens.Space.eight, bottom = OrreryTokens.Space.eight),
        verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().testTag(SHEET_HEAD_TAG),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
        ) {
            Row(
                modifier = Modifier
                    .testTag(SHEET_KIND_DIVIDER_TAG)
                    .drawBehind {
                        val edge = OrreryTokens.Size.hairline.toPx()
                        drawLine(OrreryTokens.Line.soft, Offset(size.width - edge / 2, 0f), Offset(size.width - edge / 2, size.height), edge)
                    }
                    .padding(end = OrreryTokens.Space.twelve),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.eight),
            ) {
                SheetFace(head)
                Text(
                    SHEET_KIND_WORDS.inLabelCase(),
                    modifier = Modifier.testTag(SHEET_KIND_TAG),
                    style = OrreryTokens.Type.label,
                    color = OrreryTokens.Ink.three,
                    maxLines = 1,
                )
            }
            val up = head.up
            if (up != null && upClick != null) {
                Text(
                    up,
                    modifier = Modifier.testTag(SHEET_UP_TAG).clickable(onClick = upClick),
                    style = OrreryTokens.Type.small,
                    color = OrreryTokens.Role.ref,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text("/", style = OrreryTokens.Type.small, color = OrreryTokens.Ink.four)
            }
            Text(
                head.name,
                modifier = Modifier.testTag(SHEET_NAME_TAG).weight(1f),
                style = OrreryTokens.Type.body.copy(fontWeight = OrreryTokens.Font.Weight.bold),
                color = OrreryTokens.Ink.one,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            SheetCloseButton(onClose)
        }
        if (head.pills.isNotEmpty()) {
            FlowRow(
                modifier = Modifier.fillMaxWidth().testTag(SHEET_STATE_TAG),
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
                verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                head.pills.forEachIndexed { index, pill ->
                    Chip(pill.text, chipToneOf(pill.tone), Modifier.testTag(SHEET_PILL_TAG_PREFIX + index))
                }
            }
        }
    }
}

/** The tag of the kind word's cell, the face and "working on", which a hairline sets off on its right. */
internal const val SHEET_KIND_DIVIDER_TAG = "sheet-kind-cell"

/** A pill's tone as a chip's: the quiet tone is the plain chip. */
internal fun chipToneOf(tone: WordTone): ChipTone = when (tone) {
    WordTone.LIVE -> ChipTone.Live
    WordTone.ATTENTION -> ChipTone.Attention
    WordTone.QUIET -> ChipTone.Neutral
    WordTone.ENGINE -> ChipTone.Engine
    WordTone.OK -> ChipTone.Ok
    WordTone.BAD -> ChipTone.Bad
}

// The face of the head: the face of the link it hangs from, and the design's icon for All.
@Composable
private fun SheetFace(head: SheetHead) {
    val face = head.face
    if (face == null) GlyphIcon(Glyph.DESIGN, OrreryTokens.Ink.one) else WorkFaceMark(head.faceKey, head.faceId, face, OrreryTokens.Size.gauge)
}

// The band under a contract's head: one chip per contract of its design, in start order, scrolling sideways. A chip leads
// with its epic's rim once it has one, then its name over its stand's short words in their tone; the current one is on the
// raised ground with a focus hairline and its name in bold, and opens nothing. A tap on another shows that contract.
@Composable
private fun SheetChips(chips: List<ContractChip>, onChip: (WorkLink) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(SHEET_CHIPS_TAG)
            .horizontalScroll(rememberScrollState())
            .padding(start = HEAD_INSET, end = HEAD_INSET, top = OrreryTokens.Space.four, bottom = OrreryTokens.Space.eight),
        horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
    ) {
        chips.forEach { chip ->
            val shape = RoundedCornerShape(OrreryTokens.Radius.two)
            Row(
                modifier = Modifier
                    .testTag("sheet-chip:${chip.link.id}")
                    .semantics { selected = chip.current }
                    .clip(shape)
                    .then(
                        if (chip.current) {
                            Modifier
                                .background(OrreryTokens.Surface.raised, shape)
                                .border(OrreryTokens.Size.hairline, OrreryTokens.Role.focus, shape)
                        } else {
                            Modifier.clickable(role = Role.Button, onClick = { onChip(chip.link) })
                        },
                    )
                    .padding(horizontal = OrreryTokens.Space.eight, vertical = OrreryTokens.Space.four),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(OrreryTokens.Space.four),
            ) {
                chip.rim?.let { EpicMark(chip.link.id, it, OrreryTokens.Size.glyph) }
                Column(verticalArrangement = Arrangement.spacedBy(OrreryTokens.Space.two)) {
                    Text(
                        chip.name,
                        style = OrreryTokens.Type.small.copy(
                            fontWeight = if (chip.current) OrreryTokens.Font.Weight.bold else OrreryTokens.Font.Weight.regular,
                        ),
                        color = if (chip.current) OrreryTokens.Ink.one else OrreryTokens.Ink.three,
                        maxLines = 1,
                    )
                    Text(chip.words, style = OrreryTokens.Type.small, color = toneColourOf(chip.tone), maxLines = 1)
                }
            }
        }
    }
}

// The X arms of the close control, on the sixteen grid the round 8 glyphs are drawn on: from four to twelve, one and a
// half wide.
private const val CLOSE_INSET = 4f / 16f
private const val CLOSE_STROKE = 1.5f / 16f

// The close control at the end of the head: a touch square with an X in the second ink, named "Close" for the reader since
// it shows no words. It calls [onClose].
@Composable
private fun SheetCloseButton(onClose: () -> Unit) {
    val ink = OrreryTokens.Ink.two
    Box(
        modifier = Modifier
            .testTag(SHEET_CLOSE_TAG)
            .size(OrreryTokens.Size.controlTouch)
            .clickable(role = Role.Button, onClick = onClose)
            .semantics { contentDescription = "Close" },
        contentAlignment = Alignment.Center,
    ) {
        Canvas(modifier = Modifier.size(OrreryTokens.Size.icon)) {
            val inset = size.width * CLOSE_INSET
            val stroke = size.width * CLOSE_STROKE
            drawLine(ink, Offset(inset, inset), Offset(size.width - inset, size.height - inset), stroke, StrokeCap.Round)
            drawLine(ink, Offset(size.width - inset, inset), Offset(inset, size.height - inset), stroke, StrokeCap.Round)
        }
    }
}

/**
 * The Contracts.Get answers a conversation's phone sheet has read, by contract id, held per conversation screen: a
 * contract's body writes each read it makes, and the sheet's head reads its pills from the one it holds. Compose-observable,
 * so the head follows each read as it lands.
 */
internal class ContractGets {
    private val reads = mutableStateMapOf<String, ContractRecordRow>()

    /** The newest Get of [id] the sheet has read, or null while none has. */
    fun of(id: String): ContractRecordRow? = reads[id]

    /** Holds [record] as the newest Get of its contract. */
    fun hold(record: ContractRecordRow) {
        reads[record.contract.id] = record
    }
}

/**
 * The record a phone sheet draws its subjects from, as the conversation's screen holds it at [now] in unix seconds: the
 * conversation's [conversation] id, its [work] links, its [designs], the epics it steers with their details, and the
 * [contracts] listed. The designs are read, and their questions answered, through [stages]; the contracts' Gets are held in
 * [gets]. [ended] is whether the conversation has stopped or failed, which a design's head says while a contract waits.
 */
internal class SheetRecord(
    val client: OrreryClient,
    val conversation: String,
    val work: List<WorkLink>,
    val designs: List<DesignRow>,
    val held: HeadEpics,
    val contracts: List<ContractRow>,
    val now: Long,
    val stages: DesignStages,
    val gets: ContractGets,
    val ended: Boolean = false,
)

/**
 * What the sheet shows of an open subject: the [subject], its [head], the design link its head's up names, which is [up]
 * (null when the thing belongs to no design of the conversation), and the [chips] of the band under a contract's head,
 * empty for anything else.
 */
internal class SheetView(
    val subject: SheetSubject,
    val head: SheetHead,
    val up: WorkLink?,
    val chips: List<ContractChip> = emptyList(),
)

/**
 * The view of the open [subject] over [record], or null when no sheet is open. A design the conversation no longer draws
 * opens no sheet. "+N" opens the list, whose head is the design icon and names the number of things it holds.
 */
internal fun sheetViewOf(subject: SheetSubject?, record: SheetRecord): SheetView? = when (subject) {
    null -> null
    SheetSubject.All -> {
        val things = designBlocksOf(record.conversation, record.designs, record.held, record.contracts).size +
            looseEpicsOf(record.conversation, record.designs, record.held, record.contracts).size
        SheetView(
            SheetSubject.All,
            SheetHead(face = null, faceKey = WORK_ALL, faceId = "", up = null, name = "$things things", pills = emptyList()),
            up = null,
        )
    }
    is SheetSubject.Thing -> thingViewOf(subject, record)
}

// The view of a design, contract or epic (round 8, recordPage on touch; web/src/heldcard.tsx HeldSheet). A design is
// named by its short name and faced by its dots, with its pills read from its contracts or, before it has any, from its
// record. A contract or an epic reached through a design is faced by that design's dots, and its up names the design; an
// epic with no design is faced by its rim, a contract with no design by its doc in its stand's tone. An epic's pills are
// its state and its blocker; a contract's is its one pill, and its band holds its design's contracts.
private fun thingViewOf(subject: SheetSubject.Thing, record: SheetRecord): SheetView? {
    val link = subject.link
    val owner = owningDesignOf(link, record)
    val up = owner?.let { design -> record.work.firstOrNull { it.kind == WorkKind.DESIGN && it.id == design.id } }
    val ownerFace = owner?.let { WorkFace.Design(designDots(it)) }
    return when (link.kind) {
        WorkKind.DESIGN -> {
            val design = designBlocksOf(record.conversation, record.designs, record.held, record.contracts)
                .firstOrNull { it.key == link.key }?.design ?: return null
            val pills = designPills(design, loadedRecordOf(record, design.id), record.now, record.ended)
            SheetView(subject, SheetHead(WorkFace.Design(designDots(design)), link.key, link.id, null, designShortNameOf(design), pills), null)
        }
        WorkKind.EPIC -> {
            val detail = record.held.details[link.id]
            val epic = detail?.epic ?: record.held.steered.firstOrNull { it.id == link.id }
            val face = ownerFace ?: epic?.let { epicLinkOf(it, detail).face } ?: link.face
            val head = SheetHead(
                face = face,
                faceKey = link.key,
                faceId = link.id,
                up = up?.name,
                name = epic?.slug ?: link.name,
                pills = detail?.let { epicPills(it, record.now) }.orEmpty(),
            )
            SheetView(subject, head, up)
        }
        WorkKind.CONTRACT -> {
            val get = record.gets.of(link.id)
            val listed = record.contracts.firstOrNull { it.id == link.id } ?: get?.contract
            val heldContract = owner?.let { design ->
                design.contracts.firstOrNull { it.id == link.id }?.let { HeldContract(it, design.contracts) }
            }
            val face = ownerFace ?: listed?.let { WorkFace.Contract(contractTone(it, get, null)) } ?: link.face
            val head = SheetHead(
                face = face,
                faceKey = link.key,
                faceId = link.id,
                up = up?.name,
                name = link.name,
                pills = listed?.let { contractPills(it, get, heldContract, record.now) }.orEmpty(),
            )
            SheetView(subject, head, up, chips = owner?.let { chipsOf(it, link.id, record) }.orEmpty())
        }
    }
}

// The record of [design] once its read has answered, else null.
private fun loadedRecordOf(record: SheetRecord, design: String): DesignRecordRow? =
    (record.stages.loadOf(design) as? DesignLoad.Loaded)?.record

// The chips of the band under a contract's head: each contract of [design] in start order, named by its slug and saying its
// stand in its tone, the one open marked current, and an accepted one led by its epic's rim.
private fun chipsOf(design: DesignRow, current: String, record: SheetRecord): List<ContractChip> {
    val gets = record.gets.of(current)?.let { mapOf(current to it) }.orEmpty()
    return design.contracts.sortedBy { it.position }.map { contract ->
        val stand = standOf(contract, design.contracts, gets)
        val rim = contract.epic.takeIf { it.isNotEmpty() }?.let { epic ->
            val detail = record.held.details[epic]
            epicMarkOf(detail?.requirements.orEmpty(), detail?.centre.orEmpty())
        }
        ContractChip(contractLinkOf(contract), contractSlug(contract.id), stand.words, stand.tone, contract.id == current, rim)
    }
}

// The design of the conversation, not the stand-in a contract with no design is given, that holds the contract or epic
// [link] names.
private fun owningDesignOf(link: WorkLink, record: SheetRecord): DesignRow? {
    if (link.kind == WorkKind.DESIGN) return null
    return record.designs.firstOrNull { design ->
        design.conversation == record.conversation && !isStandIn(design) && design.contracts.any { contract ->
            if (link.kind == WorkKind.EPIC) contract.epic == link.id else contract.id == link.id
        }
    }
}

/**
 * The work link the sheet's [view] lights, as the work links take it: the first of [work] while its own thing is open or
 * the design it names is, [WORK_ALL] while the list is open or the open thing is reached through a later link, and null
 * while no sheet is open.
 */
internal fun workLitOf(view: SheetView?, work: List<WorkLink>): String? {
    if (view == null) return null
    val subject = view.subject
    if (subject == SheetSubject.All) return WORK_ALL
    val reached = work.firstOrNull { it.key == subject.key } ?: view.up
    return when {
        reached == null -> null
        reached.key == work.firstOrNull()?.key -> reached.key
        else -> WORK_ALL
    }
}

/**
 * What a phone sheet's bodies act on: [show] switches the sheet to a subject, [fold] folds it back to the conversation,
 * [live] is whether the conversation is live, and the rest are the screens an epic or contract body opens from the
 * conversation, as MainActivity opens them full-screen from it.
 */
internal class SheetActions(
    val show: (SheetSubject) -> Unit,
    val fold: () -> Unit,
    val live: Boolean,
    val onOpenStep: (epic: String, step: StepRow) -> Unit,
    val onOpenPhase: (epic: String, task: String, phase: Phase) -> Unit,
    val onOpenContract: (id: String, live: Boolean) -> Unit,
    val listedSteerer: (steering: String) -> Pane?,
    val onSteered: (steering: String) -> Unit,
    val onAbout: (RowAbout) -> Unit,
)

/**
 * The body of [subject] under the head: round 8's list for All, which switches the sheet to a kid it taps; a design's
 * block, which does the same; or an epic's or a contract's screen drawn without its title row. Each body is kept by its
 * subject's key, so a switch of subject starts the body afresh.
 */
@Composable
internal fun SheetBody(subject: SheetSubject, record: SheetRecord, actions: SheetActions) {
    key(subject.key) {
        when (subject) {
            SheetSubject.All -> AllBody(record, actions)
            is SheetSubject.Thing -> ThingBody(subject.link, record, actions)
        }
    }
}

// The list "+N" opens. A design's head says what its record says once it is read, so each design with no contracts yet,
// whose words come from its record alone, is read as the list opens.
@Composable
private fun AllBody(record: SheetRecord, actions: SheetActions) {
    val blocks = designBlocksOf(record.conversation, record.designs, record.held, record.contracts)
    val loose = looseEpicsOf(record.conversation, record.designs, record.held, record.contracts)
    val unread = blocks.filter { it.design.contracts.isEmpty() }.map { it.design.id }
    LaunchedEffect(unread) { unread.forEach(record.stages::start) }
    WorkSheetBody(
        designs = blocks,
        loose = loose,
        now = record.now,
        recordOf = { id -> loadedRecordOf(record, id) },
        onOpenDesign = { block -> actions.show(SheetSubject.Thing(designLinkOf(block.design))) },
        onOpen = { kidKey -> openedKid(blocks.flatMap { it.kids } + loose, kidKey, actions.show) },
    )
}

@Composable
private fun ThingBody(link: WorkLink, record: SheetRecord, actions: SheetActions) {
    when (link.kind) {
        WorkKind.DESIGN -> DesignBody(link, record, actions)
        WorkKind.EPIC -> EpicScreen(
            client = record.client,
            epicId = link.id,
            onBack = actions.fold,
            onOpenStep = { step -> actions.onOpenStep(link.id, step) },
            onOpenContract = { actions.onOpenContract(link.id, false) },
            onOpenPhase = { task, phase -> actions.onOpenPhase(link.id, task, phase) },
            onTalk = { _ -> actions.fold() },
            listedSteerer = actions.listedSteerer,
            onSteered = actions.onSteered,
            now = { record.now },
            titled = false,
        )
        WorkKind.CONTRACT -> SheetContract(link, record, actions)
    }
}

// A design's page, drawn from its read: the record once Designs.Get has answered, else a note of the read. Its questions
// answer through the design stages, and its contract rows open their contracts. A design no longer drawn draws nothing, as
// its sheet is not open (see sheetViewOf).
@Composable
private fun DesignBody(link: WorkLink, record: SheetRecord, actions: SheetActions) {
    val drawn = designBlocksOf(record.conversation, record.designs, record.held, record.contracts).any { it.key == link.key }
    if (!drawn) return
    val stages = record.stages
    LaunchedEffect(link.id) { stages.start(link.id) }
    when (val load = stages.loadOf(link.id)) {
        is DesignLoad.Loaded -> DesignPage(
            record = load.record,
            now = record.now,
            thread = { question -> DesignQuestionThread(stages, link.id, question) },
            onOpenContract = { contract -> actions.show(SheetSubject.Thing(contractLinkOf(contract))) },
        )
        DesignLoad.Loading -> InlineNote(LOADING_WORDS, NoteTone.Quiet, Modifier.padding(OrreryTokens.Space.sixteen))
        DesignLoad.Missing -> InlineNote(DESIGN_MISSING, NoteTone.Quiet, Modifier.padding(OrreryTokens.Space.sixteen))
        DesignLoad.Failed -> InlineNote(DESIGN_UNAVAILABLE, NoteTone.Error, Modifier.padding(OrreryTokens.Space.sixteen))
    }
}

// A design question's thread, which answers through the design stages: the owner's words, or the recommendation, sent for
// the question of [design].
@Composable
private fun DesignQuestionThread(stages: DesignStages, design: String, question: DesignQuestionRow) {
    QuestionThread(
        question = question,
        place = ThreadPlace.DESIGN,
        send = stages.sendOf(design, question),
        onAnswer = { words -> stages.answer(design, question, words, accept = false) },
        onAccept = { stages.answer(design, question, words = "", accept = true) },
    )
}

/** A contract's read on the sheet: nothing yet, the record with the epic it became once accepted, no contract, or a failure. */
private sealed interface ContractRead {
    data object Loading : ContractRead

    data class Read(val record: ContractRecordRow, val epic: EpicDetail?) : ContractRead

    data object Missing : ContractRead

    data object Failed : ContractRead
}

// A contract's page on the sheet, as the contract opened from its link reads it: the contract as Contracts.Get serves it,
// with the design's questions about it, its accept bar at the foot and, once accepted, its work, which the page opens on.
// The body is tagged as the sheet's contract body has always been, and reads the contract again after each write.
@Composable
private fun SheetContract(link: WorkLink, record: SheetRecord, actions: SheetActions) {
    val client = record.client
    val stages = record.stages
    val id = link.id
    val scope = rememberCoroutineScope()
    var read by remember(id) { mutableStateOf<ContractRead>(ContractRead.Loading) }
    var bar by remember(id) { mutableStateOf<BarSend>(BarSend.Idle) }
    var note by remember(id) { mutableStateOf("") }
    val owner = owningDesignOf(link, record)
    // readInto reads the contract and holds what it found; a Get it found is the sheet's head's too.
    suspend fun readInto() {
        val found = readContract(client, id)
        (found as? ContractRead.Read)?.let { record.gets.hold(it.record) }
        read = found
    }
    LaunchedEffect(id) { readInto() }
    LaunchedEffect(owner?.id) { owner?.let { stages.start(it.id) } }

    // reload reads the contract again, once a write has changed it.
    suspend fun reload() {
        readInto()
    }

    // writeRow makes one keep or strike of an addition: a landed write reads the contract again, and a refusal or a
    // failure is the note under the page.
    fun writeRow(call: () -> ContractCallResult) {
        scope.launch {
            note = try {
                when (val result = withContext(Dispatchers.IO) { call() }) {
                    is ContractCallResult.Refused -> failureWordsOf(result.reason)
                    is ContractCallResult.Done -> {
                        reload()
                        ""
                    }
                }
            } catch (error: IOException) {
                failureWordsOf(error.message)
            }
        }
    }

    // settle makes one accept, set aside or reopen, which the bar shows while it is sent: a landed one reads the contract
    // again, and a refusal or a failure is the bar's reason.
    fun settle(call: () -> ContractCallResult) {
        if (bar == BarSend.Sending) return
        bar = BarSend.Sending
        scope.launch {
            bar = try {
                when (val result = withContext(Dispatchers.IO) { call() }) {
                    is ContractCallResult.Refused -> BarSend.Failed(failureWordsOf(result.reason))
                    is ContractCallResult.Done -> {
                        reload()
                        BarSend.Idle
                    }
                }
            } catch (error: IOException) {
                BarSend.Failed(failureWordsOf(error.message))
            }
        }
    }

    // shown tells the server the owner was shown rows of a version. A mark that landed reads the contract again, so its
    // unread rows drop from the page.
    fun shown(version: Long, rows: List<String>) {
        scope.launch {
            try {
                if (withContext(Dispatchers.IO) { client.markShown(id, version, rows) }.isNotEmpty()) reload()
            } catch (error: IOException) {
                note = failureWordsOf(error.message)
            }
        }
    }

    val aboutAndFold: (RowAbout) -> Unit = { about ->
        actions.onAbout(about)
        actions.fold()
    }
    val openEpic: () -> Unit = {
        val epic = (read as? ContractRead.Read)?.epic
        val mark = epicMarkOf(epic?.requirements.orEmpty(), epic?.centre.orEmpty())
        actions.show(SheetSubject.Thing(WorkLink("epic:$id", WorkKind.EPIC, id, epic?.epic?.slug ?: link.name, WorkFace.Epic(mark))))
    }
    Column(modifier = Modifier.fillMaxSize().testTag(SHEET_CONTRACT_TAG)) {
        when (val current = read) {
            ContractRead.Loading -> InlineNote(LOADING_WORDS, NoteTone.Quiet, Modifier.padding(OrreryTokens.Space.sixteen))
            ContractRead.Missing -> InlineNote(CONTRACT_MISSING, NoteTone.Quiet, Modifier.padding(OrreryTokens.Space.sixteen))
            ContractRead.Failed -> InlineNote(CONTRACT_UNAVAILABLE, NoteTone.Error, Modifier.padding(OrreryTokens.Space.sixteen))
            is ContractRead.Read -> {
                val contract = current.record
                val epic = current.epic
                val work: (@Composable () -> Unit)? = if (contract.contract.state == "accepted" && epic != null) {
                    { SheetContractWork(contract.stage.work, epic, openEpic) }
                } else {
                    null
                }
                ContractPage(
                    record = contract,
                    stage = contract.stage,
                    questions = owner?.let { questionsOf(stages.loadOf(it.id), id) }.orEmpty(),
                    onKeep = { addition -> writeRow { client.keepAddition(id, addition) } },
                    onStrike = { addition -> writeRow { client.strikeAddition(id, addition) } },
                    onShown = { version, rows -> shown(version, rows) },
                    onAbout = if (actions.live) aboutAndFold else null,
                    thread = { question -> owner?.let { DesignQuestionThread(stages, it.id, question) } },
                    work = work,
                    foot = {
                        ContractAcceptBar(
                            contract = contract.contract,
                            left = contract.stage.left,
                            states = contract.states,
                            send = bar,
                            onAccept = { settle { client.acceptContract(id) } },
                            onSetAside = { words -> settle { client.setAsideContract(id, words) } },
                            onReopen = { settle { client.reopenContract(id) } },
                            onTalk = if (actions.live) actions.fold else null,
                            onOpenEpic = openEpic,
                        )
                        if (note.isNotEmpty()) InlineNote(note, NoteTone.Error, Modifier.testTag(SHEET_CONTRACT_NOTE_TAG))
                    },
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}

// The questions a design's stage asked about the contract [id], once the design is read: none while it is not.
private fun questionsOf(load: DesignLoad, id: String): List<DesignQuestionRow> =
    (load as? DesignLoad.Loaded)?.record?.stage?.questions.orEmpty().filter { it.contract == id }

// readContract reads the contract [id] off the main thread: its record, and its epic once it is accepted, the epic it became.
private suspend fun readContract(client: OrreryClient, id: String): ContractRead = try {
    withContext(Dispatchers.IO) {
        val record = client.contract(id) ?: return@withContext ContractRead.Missing
        val epic = if (record.contract.state == "accepted") client.epic(id) else null
        ContractRead.Read(record, epic)
    }
} catch (_: IOException) {
    ContractRead.Failed
}

// The work of an accepted contract, as its page opens on it: each requirement's state, tasks and proof, the proof read from
// the runs of the epic the contract became. The page is first drawn at the work, so it is brought into view once.
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun SheetContractWork(work: List<ContractRequirementWorkRow>, epic: EpicDetail, onOpenEpic: () -> Unit) {
    val requester = remember { BringIntoViewRequester() }
    LaunchedEffect(Unit) { requester.bringIntoView() }
    ContractWork(
        work = work,
        runs = epic.requirements.associate { it.id to it.runs },
        epic = epic.epic.slug,
        onOpenEpic = onOpenEpic,
        modifier = Modifier.bringIntoViewRequester(requester),
    )
}

// failureWordsOf is the words a failed contract call shows: its own message, or that the contract is unavailable without one.
private fun failureWordsOf(message: String?): String = if (message.isNullOrEmpty()) CONTRACT_UNAVAILABLE else message

/** The tag of a contract's body on the sheet, which the sheet's contract body has always carried. */
private const val SHEET_CONTRACT_TAG = "contract-screen"

/** The tag of the note under a contract's page on the sheet, which says why a keep, strike or mark did not land. */
private const val SHEET_CONTRACT_NOTE_TAG = "contract-note"

private const val LOADING_WORDS = "Loading..."
private const val DESIGN_MISSING = "design not found"
private const val DESIGN_UNAVAILABLE = "design unavailable"
private const val CONTRACT_MISSING = "contract not found"
private const val CONTRACT_UNAVAILABLE = "contract unavailable"

// Switches the sheet to the kid [kidKey] among [hungs], an epic or a contract, as its link.
private fun openedKid(hungs: List<Hung>, kidKey: String, show: (SheetSubject) -> Unit) {
    hungs.firstOrNull { it.key == kidKey }?.let { show(SheetSubject.Thing(linkOfKid(it))) }
}

// A kid as the work link it opens: an epic's, or a contract's, named and faced as the work links name and face them.
private fun linkOfKid(hung: Hung): WorkLink = when (hung) {
    is EpicNode -> epicLinkOf(hung.epic, hung.detail)
    is ContractNode -> WorkLink(
        hung.key,
        WorkKind.CONTRACT,
        hung.contract.id,
        contractSlug(hung.contract.id),
        WorkFace.Contract(contractFaceTone(hung.contract)),
    )
}
