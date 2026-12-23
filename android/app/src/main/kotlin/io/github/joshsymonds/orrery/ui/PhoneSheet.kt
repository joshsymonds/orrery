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
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.ui.graphics.Color
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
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
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.joshsymonds.orrery.ui.theme.Move
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import io.github.joshsymonds.orrery.ui.theme.foldFadeSpec
import io.github.joshsymonds.orrery.ui.theme.inLabelCase
import io.github.joshsymonds.orrery.ui.theme.riseFadeSpec
import io.github.joshsymonds.orrery.ui.theme.riseSpec
import io.github.joshsymonds.orrery.ui.theme.spec
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

/**
 * The content of the round 8 phone sheet's head: the state [glyph], the [kind] word, the thing's [name] in bold, and the
 * live [pill] of the second line.
 */
internal data class SheetHead(val glyph: String, val kind: String, val name: String, val pill: String)

/** What the phone sheet shows: the thing it is open on, by its [key], and its [head]. */
internal class SheetView(val key: String, val head: SheetHead)

/** The phone sheet's root node: the test tag, and the pose its node carries as [SheetPoseKey]. */
internal const val PHONE_SHEET_TAG = "phone-sheet"

/** The head row of the phone sheet: the glyph, the kind word and the name. */
internal const val SHEET_HEAD_TAG = "sheet-head"

/** The kind word of the phone sheet's head, in round 8's head row. */
internal const val SHEET_KIND_TAG = "sheet-kind"

/** The thing's name in bold on the phone sheet's head. */
internal const val SHEET_NAME_TAG = "sheet-name"

/** The second line of the phone sheet's head: the pill of where the thing stands. */
internal const val SHEET_STATE_TAG = "sheet-state"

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
 * The phone sheet round 8 draws over the dimmed conversation on touch: nothing while no sheet has been open, otherwise a
 * strip of the scrim across the top, which a press closes the sheet on, and below it the column on the side's ground,
 * rounded at its left corners and tagged [PHONE_SHEET_TAG], with the bracket's spine down its left side and its foot under
 * it, each [OrreryTokens.Space.eight] across. The sheet carries its pose, and its head row holds the glyph, the kind word,
 * the name, and the close control at its right end, over the state line. The [body] of the thing fills the rest of the
 * sheet. The close control and the back gesture call [onClose] while the sheet is open.
 *
 * [view] is what the sheet is open on, null while it is closed. Opening holds the sheet at [SheetPose.FOLDED] for
 * [OrreryTokens.Motion.Delay.rise], then unfolds it to [SheetPose.REST] over [Move.RISE], its opacity solid 30% of the way
 * through, and fades the band and the bracket in over [Move.STATE]. Closing folds the sheet back into the band over
 * [Move.FOLD], its opacity solid until 70% of the way through, and fades the band and the bracket out over [Move.LEAVE];
 * the sheet leaves the composition only once the fold is done. A switch to another thing keeps the sheet and its band at
 * rest: the old body fades out over [Move.LEAVE] and the new one in over [Move.STATE], where it stands. With [animated]
 * false, which is the system's animator duration scale at 0, each of these is a plain swap to the state after. [onDrawn]
 * is told whether the sheet is drawn, which stays true while a close folds it away.
 */
@Composable
internal fun PhoneSheet(
    view: SheetView?,
    animated: Boolean,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
    onDrawn: (Boolean) -> Unit = {},
    body: @Composable (String) -> Unit,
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
    val covering = LocalWorkSheetOpen.current
    SideEffect { onDrawn(drawn) }
    if (drawn && covering != null) DisposableEffect(covering) {
        covering.value = true
        onDispose { covering.value = false }
    }
    val shown = hold.view ?: return
    // With animations off a close removes the sheet at once; with them on it stays until it has folded away.
    if (!drawn) return
    // Read here, so each frame of the motion draws the values the sheet is at; with animations off, the target itself.
    val progress = if (animated) unfoldAnim.value else if (open) 1f else 0f
    val fading = if (animated) fadeAnim.value else if (open) 1f else 0f
    val opacity = if (animated) alphaAnim.value else if (open) 1f else 0f
    val pose = poseAt(progress, opacity)
    Column(modifier = modifier) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(OrreryTokens.Space.twentyFour)
                .graphicsLayer { alpha = fading }
                .background(Color.Black.copy(alpha = OrreryTokens.Alpha.scrim))
                .testTag(SHEET_BAND_TAG)
                .semantics { sheetFade = fading },
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .testTag(RUNNING_SCRIM_TAG)
                    .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClick = onClose),
            )
        }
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
                    SheetHeadRows(shown.head, onClose)
                    if (animated) {
                        AnimatedContent(
                            targetState = shown.key,
                            modifier = Modifier.weight(1f).fillMaxWidth(),
                            transitionSpec = { EnterTransition.None togetherWith ExitTransition.None },
                            label = "sheet-body",
                        ) { current ->
                            val bodyFade = sheetBodyFade(transition)
                            SheetBodyBox(current, bodyFade, Modifier.fillMaxSize(), body)
                        }
                    } else {
                        SheetBodyBox(shown.key, 1f, Modifier.weight(1f).fillMaxWidth(), body)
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

// A phone sheet body's box, drawn at [fade] and tagged with its thing's key, which it carries as its sheetFade.
@Composable
private fun SheetBodyBox(
    key: String,
    fade: Float,
    modifier: Modifier,
    body: @Composable (String) -> Unit,
) {
    Box(
        modifier = modifier
            .graphicsLayer { alpha = fade }
            .testTag(SHEET_BODY_TAG_PREFIX + key)
            .semantics { sheetFade = fade },
    ) {
        body(key)
    }
}

// The head of the sheet, as round 8's recordPage draws it on touch (components.css .rechead): its first line is the state
// glyph and the kind word in the label face, set off by a hairline on its right; its name in bold; and the X at the right.
// Its second line is its pill. A hairline runs under the whole head.
@Composable
private fun SheetHeadRows(head: SheetHead, onClose: () -> Unit) {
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
                StateGlyph(head.glyph)
                Text(
                    head.kind.inLabelCase(),
                    modifier = Modifier.testTag(SHEET_KIND_TAG),
                    style = OrreryTokens.Type.label,
                    color = OrreryTokens.Ink.three,
                    maxLines = 1,
                )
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
        Row(modifier = Modifier.fillMaxWidth().testTag(SHEET_STATE_TAG)) {
            Chip(head.pill, ChipTone.Live)
        }
    }
}

/** The tag of the kind word's cell, the glyph and the word, which a hairline sets off on its right. */
internal const val SHEET_KIND_DIVIDER_TAG = "sheet-kind-cell"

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
