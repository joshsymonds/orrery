package io.github.joshsymonds.orrery.ui

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import io.github.joshsymonds.orrery.api.OrreryClient
import io.github.joshsymonds.orrery.ui.theme.OrreryTokens
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request

internal const val ROUTE_TAG = "orrery.route"
internal const val IMAGE_TAG = "orrery.image"
internal val LocalImages = compositionLocalOf<ConversationImages?> { null }
private val workspaceSuffix = Regex("\\.(png|jpe?g|gif|webp)$", RegexOption.IGNORE_CASE)

internal fun isNetworkImage(url: String) =
    url.startsWith("https://", ignoreCase = true) || url.startsWith("http://", ignoreCase = true)

internal fun isWorkspaceImage(path: String): Boolean =
    !path.startsWith("//") && ".." !in path.split('/') && ':' !in path && '\\' !in path &&
        workspaceSuffix.containsMatchIn(path.substringBefore('?').substringBefore('#'))

// Never send the Orrery device or client headers to a remote picture.
private val external by lazy { OkHttpClient() }
private const val MAX_BYTES = 16L * 1024 * 1024

internal data class ConversationImages(
    val client: OrreryClient,
    val session: String = "",
    val host: String = "",
    val pane: String = "",
) {
    fun read(destination: String): Bitmap? {
        val bytes = if (isNetworkImage(destination)) {
            val request = Request.Builder().url(destination).build()
            external.newCall(request).execute().use {
                if (!it.isSuccessful || it.body.source().request(MAX_BYTES + 1)) return null
                it.body.bytes()
            }
        } else {
            val path = Uri.decode(destination.substringBefore('?').substringBefore('#'))
            client.conversationImage(session, host, pane, path) ?: return null
        }
        // Downsample large originals before allocating pixels.
        val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
        options.inJustDecodeBounds = false
        options.inSampleSize = 1
        while (maxOf(options.outWidth, options.outHeight) / options.inSampleSize > 4096) options.inSampleSize *= 2
        return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    }
}

@Composable
internal fun MediaText(
    text: AnnotatedString,
    color: Color,
    modifier: Modifier = Modifier,
    fontSize: TextUnit = TextUnit.Unspecified,
    fontWeight: FontWeight? = null,
    style: TextStyle = LocalTextStyle.current,
    softWrap: Boolean = true,
) {
    val images = LocalImages.current
    val pictures = text.getStringAnnotations(IMAGE_TAG, 0, text.length)
    val routes = text.getStringAnnotations(ROUTE_TAG, 0, text.length)
    if (images == null || (pictures.isEmpty() && routes.isEmpty())) {
        FindText(text, modifier, color, fontSize, fontWeight, style, softWrap)
        return
    }
    var opened by remember(text) { mutableStateOf<String?>(null) }
    val linked = AnnotatedString.Builder(text).apply {
        for ((route, start, end) in routes) {
            addLink(LinkAnnotation.Url(images.client.controllerKey + "/" + route, LINK_STYLES), start, end)
        }
        for ((url, start, end) in pictures) {
            if (text.getLinkAnnotations(start, end).isEmpty() && routes.none { it.start <= start && it.end >= end }) {
                addLink(LinkAnnotation.Clickable(url, LINK_STYLES) { opened = url }, start, end)
            }
        }
    }.toAnnotatedString()
    Column(modifier) {
        FindText(linked, color = color, fontSize = fontSize, fontWeight = fontWeight, style = style, softWrap = softWrap)
        for ((url, start, end) in pictures.distinctBy { it.item }) {
            val label = text.text.substring(start, end)
            val bitmap by produceState<Bitmap?>(null, images, url) {
                value = null
                value = withContext(Dispatchers.IO) {
                    try {
                        images.read(url)
                    } catch (_: IOException) {
                        null
                    } catch (_: IllegalArgumentException) {
                        null
                    }
                }
            }
            val picture = bitmap?.asImageBitmap()
            if (picture != null) {
                val uriHandler = LocalUriHandler.current
                val target = linked.getLinkAnnotations(start, end).firstOrNull()?.item as? LinkAnnotation.Url
                val maxHeight = with(LocalDensity.current) { LocalWindowInfo.current.containerSize.height.toDp() / 2 }
                Image(picture, label, Modifier.heightIn(max = maxHeight).clickable {
                    if (target != null && target.url != url) {
                        try {
                            uriHandler.openUri(target.url)
                        } catch (_: IllegalArgumentException) {
                            opened = url
                        }
                    } else {
                        opened = url
                    }
                })
            }
            if (opened == url) {
                Dialog(onDismissRequest = { opened = null }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
                    if (picture == null) {
                        Text("Image unavailable", color = OrreryTokens.Ink.one)
                    } else {
                        Image(picture, label, Modifier.fillMaxWidth().clickable { opened = null })
                    }
                }
            }
        }
    }
}
