package io.github.joshsymonds.orrery.ui

import android.annotation.SuppressLint
import android.net.Uri
import android.webkit.WebMessage
import android.webkit.WebMessagePort
import android.webkit.WebResourceRequest
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.fillMaxWidth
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

private const val DIAGRAM_PAGE = "file:///android_asset/diagram.html"

// The WebView runs only the packaged Mermaid page. Conversation text crosses a
// message port as data. No JavaScript interface or network access is needed.
@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun Diagram(source: String, fallback: @Composable () -> Unit) {
    key(source) {
        var height by remember { mutableIntStateOf(0) }
        if (height >= 0) {
            AndroidView(
                modifier = Modifier.fillMaxWidth().height(height.coerceAtLeast(1).dp),
                factory = { context ->
                    WebView(context).apply {
                        settings.allowFileAccess = false
                        settings.allowContentAccess = false
                        settings.blockNetworkLoads = true
                        settings.javaScriptEnabled = true
                        webViewClient = object : WebViewClient() {
                            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true

                            override fun onPageFinished(view: WebView, url: String) {
                                if (url != DIAGRAM_PAGE) return
                                val (host, page) = view.createWebMessageChannel()
                                host.setWebMessageCallback(object : WebMessagePort.WebMessageCallback() {
                                    override fun onMessage(port: WebMessagePort, message: WebMessage) {
                                        height = message.data?.toIntOrNull()?.takeIf { it > 0 } ?: -1
                                    }
                                })
                                view.postWebMessage(WebMessage(source, arrayOf(page)), Uri.EMPTY)
                            }
                        }
                        loadUrl(DIAGRAM_PAGE)
                    }
                },
                onRelease = { it.destroy() },
            )
        }
        if (height <= 0) fallback()
    }
}
