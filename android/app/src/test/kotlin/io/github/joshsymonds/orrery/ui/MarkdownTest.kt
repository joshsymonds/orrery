package io.github.joshsymonds.orrery.ui

import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotSame
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

class MarkdownTest {
    @Test fun displayedAndInlineMathKeepTexSourceAndRespectCode() {
        val tex = """d^2 = \min_{\theta,\phi} \left| \Sigma^{-1/2} \right|^2"""
        for (source in listOf("[\n$tex\n]", "\\[$tex\\]", "$$\n$tex\n$$")) {
            val blocks = parseMarkdown("Example\n$source\nNext")
            assertEquals(MdBlock.Code("math", tex), blocks[1])
        }
        val plain = parseMarkdown("[\n1, 2\n]").single()
        assertTrue(plain is MdBlock.Paragraph)
        assertEquals(MdBlock.Code("txt", "[\n$tex\n]"), parseMarkdown("~~~txt\n[\n$tex\n]\n~~~").single())
        val text = parseInline("Use \\(x_1\\) and \$y^2\$ with $5 and $8")
        assertEquals(listOf("x_1", "y^2"), text.getStringAnnotations(MATH_TAG, 0, text.length).map { it.item })
        val code = parseInline("`\$y^2\$`")
        assertTrue(code.getStringAnnotations(MATH_TAG, 0, code.length).isEmpty())
    }

    @Test
    fun inlineMarkupIsRemovedAndStyled() {
        val text = parseInline("run `make it` then **stop** and *rest* ~~not~~ here")
        assertEquals("run make it then stop and rest not here", text.text)
        val styles = text.spanStyles.associate { text.text.substring(it.start, it.end) to it.item }
        assertEquals(FontWeight.Bold, styles["stop"]?.fontWeight)
        assertEquals(FontStyle.Italic, styles["rest"]?.fontStyle)
        assertTrue(styles.containsKey("make it"))
        assertTrue(styles.containsKey("not"))
    }

    @Test
    fun unmatchedMarkersStayLiteral() {
        assertEquals("a **open and `tick and 2 * 3 and snake_case_name", parseInline("a **open and `tick and 2 * 3 and snake_case_name").text)
    }

    @Test
    fun imagesKeepLabelsPathsAndOuterLinks() {
        val source = "[Desktop preview](web/build/shots/mermaid/desktop.png) · " +
            "[![Phone](https://example.org/phone.png)](https://example.org/docs)"
        val text = parseInline(source)
        assertEquals("Desktop preview · Phone", text.text)
        assertEquals(
            listOf("web/build/shots/mermaid/desktop.png", "https://example.org/phone.png"),
            text.getStringAnnotations(IMAGE_TAG, 0, text.length).map { it.item },
        )
        assertEquals("https://example.org/docs", (text.getLinkAnnotations(0, text.length).single().item as LinkAnnotation.Url).url)
        val unsafe = parseInline("![a](file:///tmp/a.png) ![b](../b.png) ![c](javascript:alert(1))")
        assertTrue(unsafe.getStringAnnotations(IMAGE_TAG, 0, unsafe.length).isEmpty())
        assertTrue(unsafe.getLinkAnnotations(0, unsafe.length).isEmpty())
    }

    @Test
    fun linksAndBareUrlsAreTappable() {
        val text = parseInline("see [the docs](https://example.com/a) or https://example.org/b.")
        assertEquals("see the docs or https://example.org/b.", text.text)
        val urls = text.getLinkAnnotations(0, text.length).map { (it.item as LinkAnnotation.Url).url }
        assertEquals(listOf("https://example.com/a", "https://example.org/b"), urls)
    }

    @Test
    fun nestedListsGetLeadsUnderTheirParentText() {
        val blocks = parseMarkdown("- one\n  - inner\n- two\n\n9. nine\n10. ten")
        val items = blocks.map { it as MdBlock.Item }
        assertEquals(listOf("•", "◦", "•", " 9.", "10."), items.map { it.marker })
        assertEquals(listOf(0, 2, 0, 0, 0), items.map { it.lead })
    }

    @Test
    fun tableKeepsEveryCellAndPadsAShortRow() {
        val blocks = parseMarkdown("| a | b |\n|---|--:|\n| `x` | **y** |\n| cut")
        val table = blocks.single() as MdBlock.Table
        assertEquals(listOf(ColumnAlign.Start, ColumnAlign.End), table.alignments)
        assertEquals(listOf(listOf("a", "b"), listOf("x", "y"), listOf("cut", "")), table.rows.map { row -> row.map { it.text } })
    }

    @Test
    fun unclosedFenceRunsToTheEnd() {
        val blocks = parseMarkdown("before\n\n```kotlin\nval x = 1\nval y")
        assertEquals("before", (blocks[0] as MdBlock.Paragraph).text.text)
        assertEquals(MdBlock.Code("kotlin", "val x = 1\nval y"), blocks[1])
    }

    @Test
    fun headingsRulesAndQuotes() {
        val blocks = parseMarkdown("## Title ##\n\n---\n\n> quoted **bit**")
        assertEquals(2, (blocks[0] as MdBlock.Heading).level)
        assertEquals("Title", (blocks[0] as MdBlock.Heading).text.text)
        assertTrue(blocks[1] is MdBlock.Rule)
        assertEquals("quoted bit", ((blocks[2] as MdBlock.Quote).blocks.single() as MdBlock.Paragraph).text.text)
    }

    @Test
    fun repeatedTextReturnsTheStoredParse() {
        val cache = MarkdownCache()
        val first = cache.blocks("**hello** `world`")
        assertSame(first, cache.blocks("**hello** `world`"))
    }

    @Test
    fun leastRecentlyUsedTextIsParsedAgainOnceEvicted() {
        val cache = MarkdownCache(capacity = 2)
        val a = cache.blocks("alpha")
        cache.blocks("beta")
        val c = cache.blocks("gamma")
        assertNotSame(a, cache.blocks("alpha"))
        assertSame(c, cache.blocks("gamma"))
    }

    @Test
    fun readingATextKeepsItAndEvictsTheLeastRecentlyUsed() {
        val cache = MarkdownCache(capacity = 2)
        val a = cache.blocks("alpha")
        val b = cache.blocks("beta")
        assertSame(a, cache.blocks("alpha"))
        val c = cache.blocks("gamma")
        assertSame(a, cache.blocks("alpha"))
        assertSame(c, cache.blocks("gamma"))
        assertNotSame(b, cache.blocks("beta"))
    }

    @Test
    fun anyInputParsesWithoutThrowing() {
        val inputs = listOf("", "`", "**", "[", "[a](", "|", "|\n|", "```", "> ", "- ", "#", "***", "\\", "<http://", "http://", ">".repeat(50))
        inputs.forEach { parseMarkdown(it) }
        val alphabet = "*_~`[]()<>|#-+:1. \n\\hps/"
        val random = java.util.Random(7)
        repeat(3000) {
            val input = String(CharArray(random.nextInt(80)) { alphabet[random.nextInt(alphabet.length)] })
            parseMarkdown(input)
            parseInline(input)
        }
    }
}
