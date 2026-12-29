package io.github.joshsymonds.orrery

import android.content.Context
import android.content.res.XmlResourceParser
import android.graphics.Color
import android.graphics.drawable.AdaptiveIconDrawable
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.xmlpull.v1.XmlPullParser

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LauncherIconTest {
    private val context: Context = ApplicationProvider.getApplicationContext()

    private data class VectorPath(val pathData: String?, val fillColor: Int?, val strokeColor: Int?, val strokeWidth: Float?)

    private fun argb(hex: String): Int = Color.parseColor(hex)

    private fun resourceId(type: String, name: String): Int {
        val id = context.resources.getIdentifier(name, type, context.packageName)
        assertNotEquals("missing @$type/$name", 0, id)
        return id
    }

    private fun attribute(parser: XmlResourceParser, name: String): String? =
        parser.getAttributeValue(ANDROID_NS, name)

    private fun parse(drawable: String, onTag: (XmlResourceParser) -> Unit) {
        val parser = context.resources.getXml(resourceId("drawable", drawable))
        try {
            while (parser.next() != XmlPullParser.END_DOCUMENT) {
                if (parser.eventType == XmlPullParser.START_TAG) onTag(parser)
            }
        } finally {
            parser.close()
        }
    }

    private fun vectorPaths(drawable: String): List<VectorPath> {
        val paths = mutableListOf<VectorPath>()
        parse(drawable) { parser ->
            if (parser.name == "path") {
                paths += VectorPath(
                    attribute(parser, "pathData"),
                    attribute(parser, "fillColor")?.let { argb(it) },
                    attribute(parser, "strokeColor")?.let { argb(it) },
                    attribute(parser, "strokeWidth")?.toFloat(),
                )
            }
        }
        return paths
    }

    private fun assertLayerViewport(drawable: String, viewport: String, centered: Boolean) {
        var sawVector = false
        var groups = 0
        parse(drawable) { parser ->
            if (parser.name == "vector") {
                sawVector = true
                assertEquals("$drawable width", DP_108, attribute(parser, "width"))
                assertEquals("$drawable height", DP_108, attribute(parser, "height"))
                assertEquals("$drawable viewportWidth", viewport, attribute(parser, "viewportWidth"))
                assertEquals("$drawable viewportHeight", viewport, attribute(parser, "viewportHeight"))
            }
            if (parser.name == "group") {
                groups++
                assertEquals("126.0", attribute(parser, "translateX"))
                assertEquals("92.0", attribute(parser, "translateY"))
            }
        }
        assertEquals(if (centered) 1 else 0, groups)
        assertTrue("$drawable has a <vector> root", sawVector)
    }

    @Test
    fun applicationIconIsTheLauncherMipmap() {
        assertEquals(resourceId("mipmap", "ic_launcher"), context.applicationInfo.icon)
    }

    @Test
    fun launcherIconInflatesToAdaptiveIconWithAllThreeLayers() {
        val drawable = context.getDrawable(resourceId("mipmap", "ic_launcher"))
        val adaptive = drawable as? AdaptiveIconDrawable
        assertNotNull("launcher icon is an AdaptiveIconDrawable", adaptive)
        assertNotNull("background layer", adaptive!!.background)
        assertNotNull("foreground layer", adaptive.foreground)
        assertNotNull("monochrome layer", adaptive.monochrome)
    }

    @Test
    fun foregroundHasSixVadaStrokesInOrder() {
        val paths = vectorPaths("ic_launcher_foreground")
        assertEquals(
            listOf("#ff4080", "#ff592f", "#ffb619", "#31d799", "#1cbcf3", "#8363ff").map { argb(it) },
            paths.map { it.strokeColor },
        )
        paths.forEach { path ->
            assertEquals(13.45f, path.strokeWidth)
            assertTrue("pathData present", !path.pathData.isNullOrBlank())
        }
        assertLayerViewport("ic_launcher_foreground", "612.0", centered = true)
    }

    @Test
    fun monochromeAndNotificationKeepTheSixPathsInWhite() {
        val foreground = vectorPaths("ic_launcher_foreground")
        for (drawable in listOf("ic_launcher_monochrome", "ic_notification")) {
            val paths = vectorPaths(drawable)
            assertEquals(6, paths.size)
            assertEquals(foreground.map { it.pathData }, paths.map { it.pathData })
            paths.forEach { path ->
                assertEquals(Color.WHITE, path.strokeColor)
                assertEquals(9f, path.strokeWidth)
            }
        }
        assertLayerViewport("ic_launcher_monochrome", "612.0", centered = true)
    }

    @Test
    fun backgroundIsOneFullViewportPathInTheVadaIconFill() {
        val paths = vectorPaths("ic_launcher_background")
        assertEquals(1, paths.size)
        assertEquals(argb("#16171e"), paths[0].fillColor)
        assertEquals("M0,0H108V108H0Z", paths[0].pathData)
        assertLayerViewport("ic_launcher_background", "108.0", centered = false)
    }

    private companion object {
        const val ANDROID_NS = "http://schemas.android.com/apk/res/android"
        const val DP_108 = "108.0dip"
    }
}
