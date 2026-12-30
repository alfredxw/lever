package app.lever.mobile.ui.chat

import android.content.Intent
import android.net.Uri
import android.util.LruCache
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.ClickableText
import androidx.compose.foundation.text.selection.DisableSelection
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.automirrored.outlined.WrapText
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.webkit.WebViewAssetLoader
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.media.LeverMedia
import app.lever.mobile.i18n.L
import app.lever.mobile.model.WorkspaceAPI
import java.io.ByteArrayInputStream
import kotlinx.coroutines.runBlocking
import app.lever.mobile.theme.LeverColors
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.iosPressClickable
import coil3.ImageLoader
import coil3.compose.AsyncImage

sealed interface MarkdownBlock {
    data class Heading(val level: Int, val text: String) : MarkdownBlock
    data class Paragraph(val text: String) : MarkdownBlock
    data class CodeBlock(val language: String, val code: String) : MarkdownBlock
    data class Quote(val text: String) : MarkdownBlock
    data class ListBlock(val ordered: Boolean, val items: List<String>) : MarkdownBlock
    data class Table(val headers: List<String>, val rows: List<List<String>>) : MarkdownBlock
    data class Image(val alt: String, val url: String) : MarkdownBlock
    data object Divider : MarkdownBlock
}

/**
 * Pure Kotlin block-level Markdown parser (JVM-testable).
 * Keeps completed message parses in a bounded LRU cache while never polluting
 * the cache with ephemeral streaming frames.
 */
object MarkdownBlockParser {
    private val completeCache = LruCache<String, List<MarkdownBlock>>(250)
    private val imageRegex = Regex("^!\\[(.*?)]\\(([^)\\s]+)(?:\\s+\"[^\"]*\")?\\)$")
    private val orderedRegex = Regex("^\\s*\\d+[.)]\\s+(.*)$")
    private val bulletRegex = Regex("^\\s*[-*+]\\s+(.*)$")
    private val tableSepRegex = Regex("^\\|?(\\s*:?-+:?\\s*\\|)+\\s*:?-+:?\\s*\\|?$")

    /**
     * Splits streaming Markdown at the last top-level blank line outside any
     * fenced code block so already-finished paragraphs/code blocks can reuse
     * [completeCache] instead of re-parsing the full document on every token.
     */
    fun splitStreamingStablePrefix(source: String): Pair<String, String> {
        var inFence = false
        var fenceChar = ' '
        var fenceLen = 0
        var lastSafeSplit = -1
        var i = 0
        val n = source.length
        var prevLineBlank = false

        while (i < n) {
            val lineStart = i
            var lineEnd = source.indexOf('\n', i)
            if (lineEnd < 0) lineEnd = n
            var trimStart = lineStart
            while (trimStart < lineEnd && (source[trimStart] == ' ' || source[trimStart] == '\t' || source[trimStart] == '\r')) {
                trimStart++
            }
            var trimEnd = lineEnd
            while (trimEnd > trimStart && (source[trimEnd - 1] == ' ' || source[trimEnd - 1] == '\t' || source[trimEnd - 1] == '\r')) {
                trimEnd--
            }
            val lineLen = trimEnd - trimStart
            if (lineLen == 0) {
                if (!inFence && lineStart > 0 && !prevLineBlank) {
                    lastSafeSplit = if (lineEnd < n) lineEnd + 1 else lineEnd
                }
                prevLineBlank = true
            } else {
                prevLineBlank = false
                val first = source[trimStart]
                if (first == '`' || first == '~') {
                    var run = 0
                    while (trimStart + run < trimEnd && source[trimStart + run] == first) run++
                    if (run >= 3) {
                        if (!inFence) {
                            inFence = true
                            fenceChar = first
                            fenceLen = run
                        } else if (first == fenceChar && run >= fenceLen && trimStart + run == trimEnd) {
                            inFence = false
                        }
                    }
                }
            }
            i = if (lineEnd < n) lineEnd + 1 else n
        }
        if (lastSafeSplit <= 0 || lastSafeSplit >= n) {
            return "" to source
        }
        return source.substring(0, lastSafeSplit) to source.substring(lastSafeSplit)
    }

    fun parseCached(source: String, isStreaming: Boolean): List<MarkdownBlock> {
        val trimmed = source.trim()
        if (trimmed.isEmpty()) return emptyList()
        if (!isStreaming) {
            completeCache.get(trimmed)?.let { return it }
            val parsed = parse(trimmed)
            completeCache.put(trimmed, parsed)
            return parsed
        }
        val (stablePrefix, activeTail) = splitStreamingStablePrefix(trimmed)
        if (stablePrefix.isEmpty()) {
            val normalized = StreamingMarkdownNormalizer.normalize(trimmed)
            return if (normalized.isEmpty()) emptyList() else parse(normalized)
        }
        val prefixKey = stablePrefix.trimEnd()
        val prefixBlocks = if (prefixKey.isEmpty()) {
            emptyList()
        } else {
            completeCache.get(prefixKey) ?: parse(prefixKey).also { completeCache.put(prefixKey, it) }
        }
        val tailNormalized = StreamingMarkdownNormalizer.normalize(activeTail.trim())
        if (tailNormalized.isEmpty()) return prefixBlocks
        val tailBlocks = parse(tailNormalized)
        if (prefixBlocks.isEmpty()) return tailBlocks
        return ArrayList<MarkdownBlock>(prefixBlocks.size + tailBlocks.size).apply {
            addAll(prefixBlocks)
            addAll(tailBlocks)
        }
    }

    fun parse(source: String): List<MarkdownBlock> {
        val lines = source.lines()
        val blocks = mutableListOf<MarkdownBlock>()
        var i = 0
        val n = lines.size

        while (i < n) {
            val line = lines[i]
            val trimmed = line.trim()

            if (trimmed.isEmpty()) {
                i++
                continue
            }

            // Fenced code block
            if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
                val fenceChar = trimmed[0]
                var fenceLen = 0
                while (fenceLen < trimmed.length && trimmed[fenceLen] == fenceChar) fenceLen++
                val lang = trimmed.substring(fenceLen).trim().lowercase()
                val codeLines = mutableListOf<String>()
                i++
                while (i < n) {
                    val cur = lines[i].trim()
                    if (cur.length >= fenceLen && cur.all { it == fenceChar }) {
                        i++
                        break
                    }
                    codeLines.add(lines[i])
                    i++
                }
                blocks.add(MarkdownBlock.CodeBlock(lang, codeLines.joinToString("\n")))
                continue
            }

            // Horizontal rule
            if (trimmed.length >= 3 && (trimmed.all { it == '-' || it == ' ' } ||
                    trimmed.all { it == '*' || it == ' ' } || trimmed.all { it == '_' || it == ' ' }) &&
                trimmed.count { it != ' ' } >= 3
            ) {
                blocks.add(MarkdownBlock.Divider)
                i++
                continue
            }

            // Heading
            if (trimmed.startsWith("#")) {
                var level = 0
                while (level < trimmed.length && level < 6 && trimmed[level] == '#') level++
                if (level < trimmed.length && trimmed[level] == ' ') {
                    blocks.add(MarkdownBlock.Heading(level, trimmed.substring(level + 1).trim()))
                    i++
                    continue
                }
            }

            // Standalone image
            val imgMatch = imageRegex.matchEntire(trimmed)
            if (imgMatch != null) {
                blocks.add(MarkdownBlock.Image(imgMatch.groupValues[1], imgMatch.groupValues[2]))
                i++
                continue
            }

            // GFM Table
            if ('|' in trimmed && i + 1 < n && tableSepRegex.matches(lines[i + 1].trim())) {
                val headers = splitTableRow(trimmed)
                i += 2
                val rows = mutableListOf<List<String>>()
                while (i < n && lines[i].trim().isNotEmpty() && '|' in lines[i]) {
                    rows.add(splitTableRow(lines[i].trim()))
                    i++
                }
                blocks.add(MarkdownBlock.Table(headers, rows))
                continue
            }

            // Blockquote
            if (trimmed.startsWith(">")) {
                val qLines = mutableListOf<String>()
                while (i < n && lines[i].trim().startsWith(">")) {
                    qLines.add(lines[i].trim().removePrefix(">").trimStart())
                    i++
                }
                blocks.add(MarkdownBlock.Quote(qLines.joinToString("\n")))
                continue
            }

            // Bullet or Ordered List
            val isBullet = bulletRegex.matches(line)
            val isOrdered = !isBullet && orderedRegex.matches(line)
            if (isBullet || isOrdered) {
                val items = mutableListOf<String>()
                val regex = if (isBullet) bulletRegex else orderedRegex
                while (i < n) {
                    val m = regex.matchEntire(lines[i]) ?: break
                    items.add(m.groupValues[1].trim())
                    i++
                }
                blocks.add(MarkdownBlock.ListBlock(ordered = isOrdered, items = items))
                continue
            }

            // Paragraph
            val pLines = mutableListOf<String>()
            while (i < n) {
                val cur = lines[i]
                val ct = cur.trim()
                if (ct.isEmpty() || ct.startsWith("```") || ct.startsWith("~~~") ||
                    ct.startsWith("#") || ct.startsWith(">") ||
                    bulletRegex.matches(cur) || orderedRegex.matches(cur) ||
                    imageRegex.matches(ct) ||
                    ('|' in ct && i + 1 < n && tableSepRegex.matches(lines[i + 1].trim()))
                ) break
                pLines.add(cur)
                i++
            }
            if (pLines.isNotEmpty()) {
                blocks.add(MarkdownBlock.Paragraph(pLines.joinToString("\n")))
            } else {
                i++
            }
        }
        return blocks
    }

    private fun splitTableRow(line: String): List<String> =
        line.trim().removePrefix("|").removeSuffix("|").split("|").map { it.trim() }
}

@Composable
fun MarkdownContentView(
    text: String,
    isStreaming: Boolean = false,
    inverted: Boolean = false,
    compact: Boolean = false,
    selectable: Boolean = true,
    spaceId: String? = null,
    deviceId: String? = null,
    imageLoader: ImageLoader? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val blocks = remember(text, isStreaming) {
        MarkdownBlockParser.parseCached(text, isStreaming)
    }
    if (blocks.isEmpty()) return

    val primaryInk = if (inverted) colors.userBubbleInk else colors.inkPrimary
    val secondaryInk = if (inverted) colors.userBubbleInk.copy(alpha = 0.78f) else colors.inkSecondary
    val bodyInk = if (compact && !inverted) secondaryInk else primaryInk
    val strongInk = if (compact && !inverted) primaryInk else null
    val bodyFontSize = if (compact) 13.sp else 15.sp
    val inlineCodeFontSize = if (compact) 12.sp else 13.5.sp
    val blockSpacing = if (compact) 5.dp else 8.dp
    val codeBg = if (inverted) colors.userBubbleCodeBg else colors.surfaceInset
    val linkColor = if (inverted) colors.userBubbleLink else colors.accentBlue

    val content: @Composable () -> Unit = {
        Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(blockSpacing)) {
            blocks.forEachIndexed { blockIndex, block ->
                key(blockIndex) {
                when (block) {
                    is MarkdownBlock.Heading -> {
                        val size = if (compact) {
                            when (block.level) {
                                1, 2, 3 -> 13.5.sp
                                else -> 13.sp
                            }
                        } else {
                            when (block.level) {
                                1 -> 20.sp
                                2 -> 18.sp
                                3 -> 16.sp
                                else -> 15.sp
                            }
                        }
                        InlineMarkdownText(
                            raw = block.text,
                            ink = primaryInk,
                            codeBg = codeBg,
                            linkColor = linkColor,
                            fontSize = size,
                            codeFontSize = inlineCodeFontSize,
                            fontWeight = FontWeight.SemiBold,
                        )
                    }
                    is MarkdownBlock.Paragraph -> {
                        InlineMarkdownText(
                            raw = block.text,
                            ink = bodyInk,
                            codeBg = codeBg,
                            linkColor = linkColor,
                            fontSize = bodyFontSize,
                            codeFontSize = inlineCodeFontSize,
                            strongColor = strongInk,
                        )
                    }
                    is MarkdownBlock.Quote -> {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (inverted) codeBg else colors.surfaceElevated)
                                .padding(horizontal = 10.dp, vertical = if (compact) 6.dp else 8.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .width(3.dp)
                                    .heightIn(min = 18.dp)
                                    .background(secondaryInk.copy(alpha = 0.45f), RoundedCornerShape(2.dp)),
                            )
                            Spacer(Modifier.width(9.dp))
                            InlineMarkdownText(
                                raw = block.text,
                                ink = secondaryInk,
                                codeBg = codeBg,
                                linkColor = linkColor,
                                fontSize = bodyFontSize,
                                codeFontSize = inlineCodeFontSize,
                                strongColor = strongInk,
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                    is MarkdownBlock.ListBlock -> {
                        Column(verticalArrangement = Arrangement.spacedBy(if (compact) 3.dp else 4.dp)) {
                            block.items.forEachIndexed { idx, item ->
                                Row(modifier = Modifier.fillMaxWidth()) {
                                    Text(
                                        text = if (block.ordered) "${idx + 1}." else "•",
                                        color = secondaryInk,
                                        fontSize = if (compact) 13.sp else 14.5.sp,
                                        modifier = Modifier.width(
                                            if (block.ordered) (if (compact) 20.dp else 24.dp)
                                            else (if (compact) 14.dp else 16.dp)
                                        ),
                                    )
                                    InlineMarkdownText(
                                        raw = item,
                                        ink = bodyInk,
                                        codeBg = codeBg,
                                        linkColor = linkColor,
                                        fontSize = bodyFontSize,
                                        codeFontSize = inlineCodeFontSize,
                                        strongColor = strongInk,
                                        modifier = Modifier.weight(1f),
                                    )
                                }
                            }
                        }
                    }
                    is MarkdownBlock.CodeBlock -> {
                        CodeBlockCard(
                            language = block.language,
                            code = block.code,
                            colors = colors,
                        )
                    }
                    is MarkdownBlock.Table -> {
                        MarkdownTableCard(
                            headers = block.headers,
                            rows = block.rows,
                            colors = colors,
                            ink = colors.inkPrimary,
                            codeBg = colors.surfaceInset,
                            linkColor = colors.accentBlue,
                        )
                    }
                    is MarkdownBlock.Image -> {
                        SafeMarkdownImageCard(
                            alt = block.alt,
                            url = block.url,
                            spaceId = spaceId,
                            deviceId = deviceId,
                            imageLoader = imageLoader,
                            colors = colors,
                        )
                    }
                    MarkdownBlock.Divider -> {
                        HorizontalDivider(
                            color = if (inverted) colors.userBubbleInk.copy(alpha = 0.16f) else colors.hairlineStrong,
                            thickness = 0.5.dp,
                        )
                    }
                }
                }
            }
        }
    }
    if (selectable) {
        SelectionContainer { content() }
    } else {
        content()
    }
}

@Suppress("DEPRECATION")
@Composable
private fun InlineMarkdownText(
    raw: String,
    ink: Color,
    codeBg: Color,
    linkColor: Color,
    fontSize: androidx.compose.ui.unit.TextUnit = 15.sp,
    codeFontSize: androidx.compose.ui.unit.TextUnit = 13.5.sp,
    strongColor: Color? = null,
    fontWeight: FontWeight = FontWeight.Normal,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val linkHandler = LocalChatLinkHandler.current
    val annotated = remember(raw, ink, codeBg, linkColor, codeFontSize, strongColor) {
        buildInlineAnnotatedString(raw, codeBg, linkColor, codeFontSize, strongColor)
    }
    ClickableText(
        text = annotated,
        style = MaterialTheme.typography.bodyLarge.copy(
            color = ink,
            fontSize = fontSize,
            fontWeight = fontWeight,
            lineHeight = (fontSize.value * 1.48f).sp,
        ),
        modifier = modifier,
        onClick = { offset ->
            annotated.getStringAnnotations("URL", offset, offset).firstOrNull()?.let { ann ->
                if (linkHandler != null) {
                    linkHandler(ann.item)
                } else {
                    when (val dest = ChatLinkResolver.classify(ann.item)) {
                        is ChatLinkDestination.Web -> openExternalWebUrl(context, dest.url)
                        is ChatLinkDestination.System -> openSystemUrl(context, dest.url)
                        else -> Unit
                    }
                }
            }
        },
    )
}

fun buildInlineAnnotatedString(
    raw: String,
    codeBg: Color,
    linkColor: Color,
    codeFontSize: androidx.compose.ui.unit.TextUnit = 13.5.sp,
    strongColor: Color? = null,
): AnnotatedString = buildAnnotatedString {
    var i = 0
    val n = raw.length
    while (i < n) {
        // Inline code `...`
        if (raw[i] == '`') {
            val end = raw.indexOf('`', i + 1)
            if (end > i + 1) {
                withStyle(
                    SpanStyle(
                        fontFamily = MonoCodeFamily,
                        background = codeBg,
                        color = strongColor ?: Color.Unspecified,
                        fontSize = codeFontSize,
                    ),
                ) {
                    append(" ${raw.substring(i + 1, end)} ")
                }
                i = end + 1
                continue
            }
        }
        // Bold **...**
        if (i + 1 < n && raw[i] == '*' && raw[i + 1] == '*') {
            val end = raw.indexOf("**", i + 2)
            if (end > i + 2) {
                withStyle(
                    SpanStyle(
                        fontWeight = FontWeight.SemiBold,
                        color = strongColor ?: Color.Unspecified,
                    ),
                ) {
                    append(raw.substring(i + 2, end))
                }
                i = end + 2
                continue
            }
        }
        // Strike ~~...~~
        if (i + 1 < n && raw[i] == '~' && raw[i + 1] == '~') {
            val end = raw.indexOf("~~", i + 2)
            if (end > i + 2) {
                withStyle(SpanStyle(textDecoration = TextDecoration.LineThrough)) {
                    append(raw.substring(i + 2, end))
                }
                i = end + 2
                continue
            }
        }
        // Italic *...*
        if (raw[i] == '*' && (i + 1 < n && raw[i + 1] != ' ' && raw[i + 1] != '*')) {
            val end = raw.indexOf('*', i + 1)
            if (end > i + 1) {
                withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
                    append(raw.substring(i + 1, end))
                }
                i = end + 1
                continue
            }
        }
        // Link [label](url)
        if (raw[i] == '[') {
            val closeBracket = raw.indexOf(']', i + 1)
            if (closeBracket > i + 1 && closeBracket + 1 < n && raw[closeBracket + 1] == '(') {
                val closeParen = raw.indexOf(')', closeBracket + 2)
                if (closeParen > closeBracket + 2) {
                    val label = raw.substring(i + 1, closeBracket)
                    val url = raw.substring(closeBracket + 2, closeParen)
                    pushStringAnnotation("URL", url)
                    withStyle(SpanStyle(color = linkColor, textDecoration = TextDecoration.Underline)) {
                        append(label)
                    }
                    pop()
                    i = closeParen + 1
                    continue
                }
            }
        }
        // Bare http(s):// autolink
        if (raw.startsWith("https://", i) || raw.startsWith("http://", i)) {
            var end = i
            while (end < n) {
                val ch = raw[end]
                if (ch.isWhitespace() || ch < '\u0021' || ch >= '\u2000' || ch in "<>\"'") break
                end++
            }
            var openParens = 0
            for (k in i until end) {
                if (raw[k] == '(') openParens++
                else if (raw[k] == ')') openParens--
            }
            while (end > i) {
                val last = raw[end - 1]
                if (last in ".,;:!?" || (last == ')' && openParens < 0)) {
                    if (last == ')') openParens++
                    end--
                } else {
                    break
                }
            }
            val minLen = if (raw.startsWith("https://", i)) 9 else 8
            if (end - i >= minLen) {
                val url = raw.substring(i, end)
                pushStringAnnotation("URL", url)
                withStyle(SpanStyle(color = linkColor, textDecoration = TextDecoration.Underline)) {
                    append(url)
                }
                pop()
                i = end
                continue
            }
        }
        append(raw[i])
        i++
    }
}

@Composable
private fun CodeBlockCard(
    language: String,
    code: String,
    colors: LeverColors,
) {
    val clipboard = LocalClipboardManager.current
    val view = LocalView.current
    var copied by remember { mutableStateOf(false) }
    var wrapLines by remember { mutableStateOf(false) }
    var showPreview by remember(language, code) { mutableStateOf(false) }
    val isMermaid = language == "mermaid"
    val isHtml = language == "html" || language == "htm" || language == "svg"
    val canPreview = isMermaid || isHtml

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surfaceInset)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
    ) {
        DisableSelection {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(colors.surfaceElevated)
                    .padding(horizontal = 11.dp, vertical = 5.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = language.ifEmpty { "text" },
                    fontFamily = MonoCodeFamily,
                    fontSize = 11.5.sp,
                    color = colors.inkTertiary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (canPreview) {
                        Text(
                            text = if (showPreview) L("源码", "Source") else if (isMermaid) L("预览图表", "Preview Diagram") else L("预览 HTML", "Preview HTML"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkPrimary,
                            modifier = Modifier
                                .iosPressClickable { showPreview = !showPreview }
                                .padding(vertical = 2.dp),
                        )
                    }
                    if (!(canPreview && showPreview)) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (wrapLines) colors.glassControlFill else Color.Transparent)
                                .semantics(mergeDescendants = true) {
                                    role = Role.Switch
                                    toggleableState = ToggleableState(wrapLines)
                                    contentDescription = if (wrapLines) {
                                        L("关闭自动换行", "Disable word wrap")
                                    } else {
                                        L("开启自动换行", "Enable word wrap")
                                    }
                                }
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    wrapLines = !wrapLines
                                }
                                .padding(horizontal = 6.dp, vertical = 2.dp),
                        ) {
                            Icon(
                                imageVector = Icons.AutoMirrored.Outlined.WrapText,
                                contentDescription = null,
                                tint = if (wrapLines) colors.inkPrimary else colors.inkSecondary,
                                modifier = Modifier.size(13.dp),
                            )
                            Text(
                                text = L("换行", "Wrap"),
                                fontSize = 11.5.sp,
                                fontWeight = if (wrapLines) FontWeight.Medium else FontWeight.Normal,
                                color = if (wrapLines) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                        modifier = Modifier
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                clipboard.setText(AnnotatedString(code))
                                copied = true
                            }
                            .padding(vertical = 2.dp),
                    ) {
                        Icon(
                            imageVector = if (copied) Icons.Outlined.Check else Icons.Outlined.ContentCopy,
                            contentDescription = L("复制代码", "Copy code"),
                            tint = if (copied) colors.runningEmerald else colors.inkSecondary,
                            modifier = Modifier.size(13.dp),
                        )
                        Text(
                            text = if (copied) L("已复制", "Copied") else L("复制", "Copy"),
                            fontSize = 11.5.sp,
                            color = if (copied) colors.runningEmerald else colors.inkSecondary,
                        )
                    }
                }
            }
        }

        if (isMermaid && showPreview) {
            MermaidInlinePreview(source = code, isDark = colors.isDark)
        } else if (isHtml && showPreview) {
            InlineHtmlArtifactPreview(
                htmlSource = code,
                isDark = colors.isDark,
            )
        } else {
            val isDiff = language == "diff" || language == "patch"
            val highlighted = remember(code, language, colors.isDark) {
                highlightCodeMonochrome(code, isDiff, colors)
            }
            val codeScrollState = rememberScrollState()
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .then(if (wrapLines) Modifier else Modifier.horizontalScroll(codeScrollState))
                    .padding(horizontal = 11.dp, vertical = 10.dp),
            ) {
                Text(
                    text = highlighted,
                    fontFamily = MonoCodeFamily,
                    fontSize = 12.5.sp,
                    lineHeight = 18.sp,
                    softWrap = wrapLines,
                    modifier = if (wrapLines) Modifier.fillMaxWidth() else Modifier,
                )
            }
        }
    }
}

private val CODE_KEYWORDS = setOf(
    "func", "fun", "fn", "def", "class", "struct", "enum", "interface", "protocol",
    "val", "var", "let", "const", "return", "if", "else", "for", "while", "when", "switch",
    "case", "break", "continue", "import", "package", "export", "async", "await", "try", "catch",
    "public", "private", "internal", "override", "suspend", "object", "type", "true", "false", "null", "nil",
)

private fun highlightCodeMonochrome(code: String, isDiff: Boolean, colors: LeverColors): AnnotatedString =
    buildAnnotatedString {
        if (isDiff) {
            code.lines().forEachIndexed { idx, line ->
                if (idx > 0) append('\n')
                val style = when {
                    line.startsWith("+") && !line.startsWith("+++") ->
                        SpanStyle(color = colors.runningEmerald, background = colors.runningEmeraldSoft)
                    line.startsWith("-") && !line.startsWith("---") ->
                        SpanStyle(color = colors.unreadRed, background = colors.unreadRedSoft)
                    line.startsWith("@@") -> SpanStyle(color = colors.inkTertiary, fontWeight = FontWeight.Medium)
                    else -> SpanStyle(color = colors.inkPrimary)
                }
                withStyle(style) { append(line) }
            }
            return@buildAnnotatedString
        }
        val lines = code.lines()
        lines.forEachIndexed { idx, line ->
            if (idx > 0) append('\n')
            val trimmed = line.trimStart()
            if (trimmed.startsWith("//") || trimmed.startsWith("#")) {
                withStyle(SpanStyle(color = colors.inkTertiary, fontStyle = FontStyle.Italic)) { append(line) }
            } else {
                val tokens = Regex("(\"[^\"]*\"|'[^']*'|\\b[A-Za-z_][A-Za-z0-9_]*\\b|\\b\\d+(?:\\.\\d+)?\\b|.)").findAll(line)
                for (t in tokens) {
                    val v = t.value
                    val style = when {
                        v.startsWith("\"") || v.startsWith("'") -> SpanStyle(color = colors.inkSecondary)
                        v in CODE_KEYWORDS -> SpanStyle(color = colors.inkPrimary, fontWeight = FontWeight.SemiBold)
                        v.firstOrNull()?.isDigit() == true -> SpanStyle(color = colors.inkSecondary)
                        else -> SpanStyle(color = colors.inkPrimary.copy(alpha = 0.88f))
                    }
                    withStyle(style) { append(v) }
                }
            }
        }
    }

private const val HTML_PREVIEW_HOST = "lever-preview.invalid"

private val BROAD_HOME_PREVIEW_WEB_ASSET_EXTENSIONS = setOf(
    "html", "htm",
    "css", "js", "mjs", "cjs",
    "json", "map", "webmanifest", "wasm",
    "glsl", "vert", "frag", "obj", "mtl", "glb", "gltf",
    "png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "avif", "bmp",
    "woff", "woff2", "ttf", "otf", "eot",
    "mp3", "mp4", "webm", "wav", "ogg", "m4a", "oga", "ogv", "m4v", "aac", "flac", "opus",
)

private val SAFE_ENV_TEMPLATE_FILENAMES = setOf(
    ".env.example", ".env.sample", ".env.template", ".env.dist",
)

private val SENSITIVE_PREVIEW_DIR_SEGMENTS = setOf(
    ".git", ".ssh", ".gnupg", ".aws", ".kube", ".azure", ".gcloud",
    ".docker", ".lever", "keychains", "launchagents", "launchdaemons",
)

private val SENSITIVE_PREVIEW_FILENAMES = setOf(
    "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk",
    "authorized_keys", ".netrc", ".npmrc", ".pypirc", ".pgpass",
    ".git-credentials", ".vault-token", "credentials", "credentials.json",
    "application_default_credentials.json", "shadow", "sudoers",
    ".htaccess", ".htpasswd",
)

private fun isSensitiveEnvSegment(seg: String): Boolean {
    if (seg != ".env" && !seg.startsWith(".env.")) return false
    return seg !in SAFE_ENV_TEMPLATE_FILENAMES
}

internal fun isSensitivePreviewPath(path: String): Boolean {
    val segments = path.replace('\\', '/').split('/').filter { it.isNotEmpty() }.map { it.lowercase() }
    val last = segments.lastOrNull() ?: return true
    for (seg in segments) {
        if (seg == "." || seg == ".." || seg in SENSITIVE_PREVIEW_DIR_SEGMENTS || isSensitiveEnvSegment(seg)) return true
    }
    return last in SENSITIVE_PREVIEW_FILENAMES
}

private fun isSensitivePreviewFilename(path: String): Boolean {
    val last = path.replace('\\', '/').split('/').lastOrNull { it.isNotEmpty() }?.lowercase() ?: return true
    if (last == "." || last == ".." || isSensitiveEnvSegment(last)) return true
    return last in SENSITIVE_PREVIEW_FILENAMES
}

internal fun isAllowedBroadHomePreviewAssetPath(relPath: String): Boolean {
    val segments = relPath.split('/').filter { it.isNotEmpty() }
    if (segments.isEmpty()) return false
    if (segments.any { it == "." || it == ".." || it.startsWith(".") }) return false
    val ext = relPath.substringAfterLast('/', relPath).substringAfterLast('.', "").lowercase()
    return ext in BROAD_HOME_PREVIEW_WEB_ASSET_EXTENSIONS
}

internal fun isAllowedPreviewAssetPath(path: String): Boolean {
    if (path.isEmpty() ||
        path.length > 4096 ||
        path.startsWith("//") ||
        path.endsWith("/") ||
        path.contains('\\') ||
        path.contains('\u0000')
    ) {
        return false
    }
    val segments = path.split('/').filter { it.isNotEmpty() }
    if (segments.isEmpty() || segments.any { it == "." || it == ".." }) {
        return false
    }
    return !isSensitivePreviewFilename(path)
}

private fun htmlPreviewMimeType(path: String, fallback: String): Pair<String, String?> {
    return when (path.substringAfterLast('.', "").lowercase()) {
        "html", "htm" -> "text/html" to "UTF-8"
        "css" -> "text/css" to "UTF-8"
        "js", "mjs", "cjs" -> "text/javascript" to "UTF-8"
        "json", "map" -> "application/json" to "UTF-8"
        "webmanifest" -> "application/manifest+json" to "UTF-8"
        "txt" -> "text/plain" to "UTF-8"
        "md" -> "text/markdown" to "UTF-8"
        "csv" -> "text/csv" to "UTF-8"
        "tsv" -> "text/tab-separated-values" to "UTF-8"
        "xml" -> "application/xml" to "UTF-8"
        "yaml", "yml" -> "text/yaml" to "UTF-8"
        "glsl", "vert", "frag", "obj", "mtl" -> "text/plain" to "UTF-8"
        "gltf" -> "model/gltf+json" to "UTF-8"
        "glb" -> "model/gltf-binary" to null
        "bin" -> "application/octet-stream" to null
        "svg" -> "image/svg+xml" to "UTF-8"
        "png" -> "image/png" to null
        "jpg", "jpeg" -> "image/jpeg" to null
        "gif" -> "image/gif" to null
        "webp" -> "image/webp" to null
        "avif" -> "image/avif" to null
        "bmp" -> "image/bmp" to null
        "ico" -> "image/x-icon" to null
        "woff2" -> "font/woff2" to null
        "woff" -> "font/woff" to null
        "ttf" -> "font/ttf" to null
        "otf" -> "font/otf" to null
        "eot" -> "application/vnd.ms-fontobject" to null
        "wasm" -> "application/wasm" to null
        "mp3" -> "audio/mpeg" to null
        "wav" -> "audio/wav" to null
        "ogg", "oga", "opus" -> "audio/ogg" to null
        "m4a" -> "audio/mp4" to null
        "aac" -> "audio/aac" to null
        "flac" -> "audio/flac" to null
        "mp4", "m4v" -> "video/mp4" to null
        "webm" -> "video/webm" to null
        "ogv" -> "video/ogg" to null
        else -> fallback.substringBefore(';').ifBlank { "application/octet-stream" } to null
    }
}

private fun htmlPreviewBaseUrl(filePath: String?): String {
    val raw = filePath?.trim()?.replace('\\', '/').orEmpty()
    if (raw.isEmpty()) return "https://$HTML_PREVIEW_HOST/preview"
    val (prefix, body) = when {
        raw.startsWith("~/") -> "/__home__/" to raw.removePrefix("~/")
        raw.startsWith("/") -> "/__abs__/" to raw.removePrefix("/")
        else -> "/__rel__/" to raw
    }
    val segments = body.split('/').filter { it.isNotEmpty() && it != "." }
    if (segments.isEmpty() || segments.contains("..")) return "https://$HTML_PREVIEW_HOST/preview"
    return "https://$HTML_PREVIEW_HOST$prefix${segments.joinToString("/") { Uri.encode(it) }}"
}

internal fun resolveAndroidPreviewAssetPath(url: Uri, baseUrl: String): String? {
    if (!url.scheme.equals("https", ignoreCase = true) || !url.host.equals(HTML_PREVIEW_HOST, ignoreCase = true)) {
        return null
    }
    val rawLower = url.toString().lowercase()
    if (rawLower.contains("%00") || rawLower.contains('\u0000') || rawLower.contains("%5c") || rawLower.contains('\\')) {
        return null
    }
    val basePath = Uri.parse(baseUrl).path ?: return null
    val rawPath = url.path ?: return null
    return resolveAndroidPreviewAssetPathStrings(rawPath, basePath)
}

internal fun resolveAndroidPreviewAssetPathStrings(rawPath: String, basePath: String): String? {
    if (rawPath.contains('\\') || rawPath.contains('\u0000')) {
        return null
    }
    val prefix = when {
        basePath.startsWith("/__rel__/") -> "/__rel__/"
        basePath.startsWith("/__abs__/") -> "/__abs__/"
        basePath.startsWith("/__home__/") -> "/__home__/"
        else -> return null
    }
    val lastSlash = basePath.lastIndexOf('/')
    if (lastSlash < 0) return null
    val baseDir = basePath.substring(0, lastSlash + 1)
    if (!baseDir.startsWith(prefix)) return null

    val isBroadHomeRoot = prefix == "/__home__/" && baseDir.length == prefix.length
    val confinedRoot = when {
        prefix == "/__rel__/" -> "/__rel__/"
        isBroadHomeRoot -> "/__home__/"
        else -> {
            // Host files stay confined to the HTML file's own directory; filesystem root `/`
            // does not expose arbitrary sibling entries.
            if (baseDir.length <= prefix.length) return null
            baseDir
        }
    }

    if (rawPath.endsWith("/") || rawPath.length <= confinedRoot.length || !rawPath.startsWith(confinedRoot)) {
        return null
    }
    val allSegments = rawPath.split('/').filter { it.isNotEmpty() }
    if (allSegments.any { it == "." || it == ".." }) {
        return null
    }

    // Enforce sensitivity strictly on the relative subpath inside the confined root/baseDir,
    // never on ancestor directories above `baseDir` (so `~/.lever/...` or `.../.docker/...` work).
    val sensitivityPath = if (rawPath.startsWith(baseDir)) {
        rawPath.removePrefix(baseDir)
    } else {
        rawPath.removePrefix(confinedRoot)
    }
    if (sensitivityPath.isEmpty() || isSensitivePreviewPath(sensitivityPath)) {
        return null
    }
    if (isBroadHomeRoot && !isAllowedBroadHomePreviewAssetPath(sensitivityPath)) {
        return null
    }

    val resolved = when (prefix) {
        "/__rel__/" -> rawPath.removePrefix("/__rel__/")
        "/__abs__/" -> "/" + rawPath.removePrefix("/__abs__/")
        "/__home__/" -> "~/" + rawPath.removePrefix("/__home__/")
        else -> return null
    }
    if (!isAllowedPreviewAssetPath(resolved)) {
        return null
    }
    return resolved
}

@Composable
internal fun InlineHtmlArtifactPreview(
    htmlSource: String,
    isDark: Boolean,
    modifier: Modifier = Modifier.fillMaxWidth().height(260.dp),
    filePath: String? = null,
    assetBinaryPath: ((String) -> String?)? = null,
) {
    val baseUrl = remember(filePath) { htmlPreviewBaseUrl(filePath) }
    val currentBaseUrl = rememberUpdatedState(baseUrl)
    val currentAssetPath = rememberUpdatedState(assetBinaryPath)
    val wrapped = remember(htmlSource, isDark) {
        val bg = if (isDark) "#141417" else "#FFFFFF"
        val fg = if (isDark) "#F4F4F6" else "#111114"
        if (htmlSource.contains("<html", ignoreCase = true)) {
            htmlSource
        } else {
            """<!DOCTYPE html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{margin:0;padding:12px;background:$bg;color:$fg;font-family:system-ui,-apple-system,sans-serif;}</style></head><body>$htmlSource</body></html>"""
        }
    }
    val loadedKey = remember { mutableStateOf("") }
    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            WebView(ctx).apply {
                settings.javaScriptEnabled = true
                settings.domStorageEnabled = true
                settings.allowFileAccess = false
                settings.allowContentAccess = false
                settings.blockNetworkLoads = false
                webViewClient = object : WebViewClient() {
                    override fun shouldInterceptRequest(
                        view: WebView,
                        request: WebResourceRequest,
                    ): WebResourceResponse? {
                        if (!request.url.host.equals(HTML_PREVIEW_HOST, ignoreCase = true)) {
                            return null
                        }
                        val rel = resolveAndroidPreviewAssetPath(request.url, currentBaseUrl.value)
                            ?: return WebResourceResponse("text/plain", "UTF-8", 403, "Forbidden", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                        val apiPath = currentAssetPath.value?.invoke(rel)
                            ?: return WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                        return try {
                            val payload = runBlocking { LeverBridge.fetchBinary(apiPath) }
                            val (mime, encoding) = htmlPreviewMimeType(rel, payload.contentType)
                            WebResourceResponse(
                                mime,
                                encoding,
                                200,
                                "OK",
                                mapOf("X-Content-Type-Options" to "nosniff"),
                                ByteArrayInputStream(payload.data),
                            )
                        } catch (_: Throwable) {
                            WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", emptyMap(), ByteArrayInputStream(ByteArray(0)))
                        }
                    }

                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                        if (request.url.host.equals(HTML_PREVIEW_HOST, ignoreCase = true)) {
                            val rel = resolveAndroidPreviewAssetPath(request.url, currentBaseUrl.value) ?: return true
                            val ext = rel.substringAfterLast('/', rel).substringAfterLast('.', "").lowercase()
                            return ext != "html" && ext != "htm"
                        }
                        val scheme = request.url.scheme?.lowercase()
                        if (scheme == "http" || scheme == "https") {
                            openExternalWebUrl(ctx, request.url.toString())
                        }
                        return true
                    }
                }
                loadedKey.value = "$baseUrl|$wrapped"
                loadDataWithBaseURL(baseUrl, wrapped, "text/html", "UTF-8", null)
            }
        },
        update = { wv ->
            val key = "$baseUrl|$wrapped"
            if (loadedKey.value != key) {
                loadedKey.value = key
                wv.loadDataWithBaseURL(baseUrl, wrapped, "text/html", "UTF-8", null)
            }
        },
        onRelease = { wv ->
            wv.stopLoading()
            wv.webViewClient = WebViewClient()
            wv.destroy()
        },
    )
}

@Composable
private fun MermaidInlinePreview(source: String, isDark: Boolean) {
    val context = LocalContext.current
    val assetLoader = remember(context) {
        WebViewAssetLoader.Builder()
            .addPathHandler("/assets/", WebViewAssetLoader.AssetsPathHandler(context))
            .build()
    }
    val html = remember(source, isDark) {
        val escaped = source.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
        val bg = if (isDark) "#141417" else "#FFFFFF"
        val theme = if (isDark) "dark" else "neutral"
        """
        <!DOCTYPE html>
        <html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
        <style>body{margin:0;padding:12px;background:$bg;overflow-x:auto;display:flex;justify-content:center;}</style>
        <script src="https://appassets.androidplatform.net/assets/Vendor/mermaid.min.js"></script>
        </head><body>
        <pre class="mermaid">$escaped</pre>
        <script>if(window.mermaid){mermaid.initialize({startOnLoad:true,theme:'$theme',securityLevel:'strict'});}</script>
        </body></html>
        """.trimIndent()
    }
    AndroidView(
        modifier = Modifier.fillMaxWidth().height(240.dp),
        factory = { ctx ->
            WebView(ctx).apply {
                settings.javaScriptEnabled = true
                settings.allowFileAccess = false
                settings.allowContentAccess = false
                settings.cacheMode = WebSettings.LOAD_NO_CACHE
                webViewClient = object : WebViewClient() {
                    override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                        assetLoader.shouldInterceptRequest(request.url)

                    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean = true
                }
                loadDataWithBaseURL("https://appassets.androidplatform.net/", html, "text/html", "UTF-8", null)
            }
        },
        update = { wv ->
            wv.loadDataWithBaseURL("https://appassets.androidplatform.net/", html, "text/html", "UTF-8", null)
        },
        onRelease = { wv ->
            wv.stopLoading()
            wv.webViewClient = WebViewClient()
            wv.destroy()
        },
    )
}

@Composable
private fun MarkdownTableCard(
    headers: List<String>,
    rows: List<List<String>>,
    colors: LeverColors,
    ink: Color,
    codeBg: Color,
    linkColor: Color,
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(10.dp))
            .horizontalScroll(rememberScrollState()),
    ) {
        Row(modifier = Modifier.background(colors.surfaceElevated)) {
            headers.forEach { cell ->
                Box(modifier = Modifier.widthIn(min = 96.dp, max = 220.dp).padding(horizontal = 10.dp, vertical = 7.dp)) {
                    InlineMarkdownText(cell, ink, codeBg, linkColor, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
                }
            }
        }
        rows.forEachIndexed { rIdx, row ->
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Row(modifier = Modifier.background(if (rIdx % 2 == 1) colors.surfaceInset.copy(alpha = 0.45f) else colors.surface)) {
                headers.indices.forEach { cIdx ->
                    val cell = row.getOrElse(cIdx) { "" }
                    Box(modifier = Modifier.widthIn(min = 96.dp, max = 220.dp).padding(horizontal = 10.dp, vertical = 6.dp)) {
                        InlineMarkdownText(cell, ink, codeBg, linkColor, fontSize = 13.sp)
                    }
                }
            }
        }
    }
}

/**
 * Security-enforced Markdown image renderer mirroring iOS LeverImageAttachmentLoader:
 * - Whitelisted Lever attachment paths load via authenticated Coil LeverMedia
 * - Arbitrary external http(s) URLs NEVER auto-fetch (prevents tracking pixels & SSRF)
 */
@Composable
private fun SafeMarkdownImageCard(
    alt: String,
    url: String,
    spaceId: String?,
    deviceId: String?,
    imageLoader: ImageLoader?,
    colors: LeverColors,
) {
    val context = LocalContext.current
    val mediaCtx = LocalChatMediaContext.current
    val effectiveDeviceId = deviceId?.takeIf { it.isNotEmpty() } ?: mediaCtx?.device?.id
    val attachmentId = remember(url) {
        Regex("^(?:/api/attachments/|/peer/v1/attachments/|lever-attachment://)([a-zA-Z0-9_-]+)$")
            .matchEntire(url.trim())?.groupValues?.getOrNull(1)
    }
    if (attachmentId != null && !effectiveDeviceId.isNullOrEmpty() && imageLoader != null) {
        val media = remember(spaceId, effectiveDeviceId, attachmentId) {
            LeverMedia.attachment(spaceId, effectiveDeviceId, attachmentId)
        }
        if (media != null) {
            AsyncImage(
                model = media,
                imageLoader = imageLoader,
                contentDescription = alt.ifBlank { L("附件图片", "Attached image") },
                contentScale = ContentScale.Fit,
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 260.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(colors.surfaceInset),
            )
            return
        }
    }

    val fileTarget = remember(url) { ChatLinkResolver.parseFileTarget(url) }
    val localBinaryPath = remember(url, fileTarget, mediaCtx, effectiveDeviceId) {
        if (fileTarget == null || mediaCtx == null || !mediaCtx.canAccessWorkspace || effectiveDeviceId.isNullOrEmpty()) {
            return@remember null
        }
        val dev = mediaCtx.device ?: return@remember null
        val docRoot = mediaCtx.docRoot
        val docPath = mediaCtx.docPath
        if (docRoot != null && docPath != null) {
            val resolvedDoc = ChatLinkResolver.resolveDocumentRelativePath(docRoot, docPath, url) ?: return@remember null
            return@remember when {
                docRoot.isHost || ChatLinkResolver.isHostPath(resolvedDoc) ->
                    if (dev.supportsHostFiles) WorkspaceAPI.rawHostFileBinaryPath(effectiveDeviceId, resolvedDoc) else null
                !mediaCtx.agentId.isNullOrEmpty() ->
                    WorkspaceAPI.rawFileBinaryPath(effectiveDeviceId, mediaCtx.agentId, docRoot.id, resolvedDoc)
                else -> null
            }
        }
        val wsMatch = if (!mediaCtx.agentId.isNullOrEmpty()) {
            ChatLinkResolver.resolveWorkspaceTarget(fileTarget, mediaCtx.roots, mediaCtx.primaryRootId)
        } else null
        if (wsMatch != null && !wsMatch.isDirectory && !mediaCtx.agentId.isNullOrEmpty()) {
            return@remember WorkspaceAPI.rawFileBinaryPath(effectiveDeviceId, mediaCtx.agentId, wsMatch.root.id, wsMatch.path)
        }
        val hostPath = ChatLinkResolver.resolveHostTarget(fileTarget)
        if (hostPath != null && dev.supportsHostFiles) {
            return@remember WorkspaceAPI.rawHostFileBinaryPath(effectiveDeviceId, hostPath)
        }
        val runId = mediaCtx.runId
        if (!runId.isNullOrEmpty()) {
            return@remember WorkspaceAPI.runPreviewBinaryPath(effectiveDeviceId, runId, "image", fileTarget.path)
        }
        null
    }
    if (localBinaryPath != null && imageLoader != null) {
        val media = remember(localBinaryPath) { LeverMedia.rawPath(localBinaryPath) }
        if (media != null) {
            AsyncImage(
                model = media,
                imageLoader = imageLoader,
                contentDescription = alt.ifBlank { fileTarget?.path?.substringAfterLast('/') ?: L("图片", "Image") },
                contentScale = ContentScale.Fit,
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 260.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(colors.surfaceInset),
            )
            return
        }
    }

    val isWebImage = remember(url) {
        val lower = url.trim().lowercase()
        lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("//")
    }
    val linkHandler = LocalChatLinkHandler.current
    val host = remember(url) { runCatching { Uri.parse(url).host }.getOrNull().orEmpty() }
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(colors.surfaceInset)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
            .iosPressClickable {
                if (isWebImage) {
                    val targetUrl = if (url.trim().startsWith("//")) "https:${url.trim()}" else url.trim()
                    openExternalWebUrl(context, targetUrl)
                } else {
                    linkHandler?.invoke(url)
                }
            }
            .padding(horizontal = 12.dp, vertical = 9.dp),
    ) {
        Icon(Icons.Outlined.Image, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = alt.ifBlank { if (isWebImage) L("外部图片（已拦截自动加载）", "External image (auto-load blocked)") else L("图片未加载", "Image not loaded") },
                style = MaterialTheme.typography.labelMedium,
                color = colors.inkPrimary,
                maxLines = 1,
            )
            Text(
                text = if (isWebImage && host.isNotEmpty()) L("$host · 点击在浏览器查看", "$host · Tap to open in browser") else url,
                style = MaterialTheme.typography.bodySmall,
                color = colors.inkTertiary,
                maxLines = 1,
            )
        }
        Icon(Icons.AutoMirrored.Outlined.OpenInNew, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(15.dp))
    }
}
