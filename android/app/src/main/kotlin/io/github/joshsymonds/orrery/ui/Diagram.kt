package io.github.joshsymonds.orrery.ui

import android.annotation.SuppressLint
import android.net.Uri
import android.webkit.WebMessage
import android.webkit.WebMessagePort
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.unit.IntSize
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView

private const val MATH_PAGE = "file:///android_asset/math.html"
private const val DIAGRAM_PAGE = "file:///android_asset/diagram.html"

// The WebView runs only the packaged Mermaid or KaTeX page. Conversation text crosses a
// message port as data. No JavaScript interface or network access is needed.
@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun Diagram(
    source: String,
    math: Boolean = false,
    inline: ((IntSize?) -> Unit)? = null,
    fallback: @Composable () -> Unit,
) {
    val document = if (inline != null) "$MATH_PAGE#inline" else if (math) MATH_PAGE else DIAGRAM_PAGE
    key(source, document) {
        var height by remember { mutableIntStateOf(0) }
        if (height >= 0) {
            AndroidView(
                modifier = Modifier.fillMaxWidth().height(height.coerceAtLeast(1).dp),
                factory = { context ->
                    WebView(context).apply {
                        setBackgroundColor(android.graphics.Color.TRANSPARENT)
                        settings.allowFileAccess = false
                        settings.allowContentAccess = false
                        settings.blockNetworkLoads = true
                        settings.javaScriptEnabled = true
                        webViewClient = object : WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true

                            override fun onPageFinished(view: WebView, url: String) {
                                if (url != document) return
                                val (host, page) = view.createWebMessageChannel()
                                host.setWebMessageCallback(object : WebMessagePort.WebMessageCallback() {
                                    override fun onMessage(port: WebMessagePort, message: WebMessage) {
                                        val size = message.data.orEmpty().split(',')
                                        height = size.first().toIntOrNull()?.takeIf { it > 0 } ?: -1
                                        val width = size.getOrNull(1)?.toIntOrNull() ?: 0
                                        inline?.invoke(if (height > 0 && width > 0) IntSize(width, height) else null)
                                    }
                                })
                                view.postWebMessage(WebMessage(source, arrayOf(page)), Uri.EMPTY)
                            }
                        }
                        loadUrl(document)
                    }
                },
                onRelease = { it.destroy() },
            )
        }
        if (height <= 0) fallback()
    }
}

// The annotated string retains the literal source for copy, find and fallback.
// An unsupported expression drops its placeholder and reveals the same text.
@Composable
internal fun inlineEquations(text: AnnotatedString): Map<String, InlineTextContent> {
    val ranges = text.getStringAnnotations(MATH_TAG, 0, text.length)
    if (ranges.isEmpty()) return emptyMap()
    val density = LocalDensity.current
    val content = mutableMapOf<String, InlineTextContent>()
    for (range in ranges) {
        if (text.spanStyles.any { it.start < range.end && it.end > range.start && it.item.background != androidx.compose.ui.graphics.Color.Unspecified }) continue
        var size by remember(range) { mutableStateOf<IntSize?>(IntSize(24, 24)) }
        val measured = size ?: continue
        val box = with(density) {
            Placeholder(measured.width.dp.toSp(), measured.height.dp.toSp(), PlaceholderVerticalAlign.TextCenter)
        }
        content["math-${range.start}"] = InlineTextContent(box) {
            Diagram(range.item, inline = { size = it }) {}
        }
    }
    return content
}
