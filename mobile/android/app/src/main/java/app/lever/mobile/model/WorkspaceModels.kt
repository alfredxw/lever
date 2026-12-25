package app.lever.mobile.model

import androidx.compose.runtime.Immutable
import app.lever.mobile.core.LeverBridge
import kotlinx.serialization.Serializable
import java.net.URLEncoder

@Immutable
@Serializable
data class WorkspaceFileEntry(
    val name: String,
    val path: String,
    val directory: Boolean = false,
    val size: Long = 0L,
    val gitIgnored: Boolean? = null,
) {
    val isIgnored: Boolean get() = gitIgnored == true
}

@Immutable
@Serializable
data class WorkspaceFileContent(
    val path: String = "",
    val content: String = "",
    val truncated: Boolean = false,
    val version: String = "",
)

@Serializable
data class WorkspaceFileWriteRequest(
    val content: String,
    val version: String,
    val rootPath: String,
)

@Immutable
@Serializable
data class WorkspaceFileMatch(
    val rootId: String = "",
    val path: String = "",
    val line: Int = 0,
    val column: Int = 0,
    val endColumn: Int = 0,
    val text: String = "",
)

@Immutable
@Serializable
data class WorkspaceFileSearch(
    val matches: List<WorkspaceFileMatch>? = null,
    val truncated: Boolean? = null,
    val truncatedReason: String? = null,
    val cappedFiles: Map<String, Boolean>? = null,
)

@Immutable
@Serializable
data class WorkspaceGitSummary(
    val root: WorkspaceRoot,
    val branch: String? = null,
    val head: String? = null,
    val upstream: String? = null,
    val ahead: Int? = null,
    val behind: Int? = null,
    val files: Int = 0,
    val additions: Int = 0,
    val deletions: Int = 0,
    val truncated: Boolean? = null,
    val error: String? = null,
)

@Immutable
@Serializable
data class WorkspaceDiffFile(
    val path: String,
    val status: String = "M",
    val additions: Int = 0,
    val deletions: Int = 0,
    val binary: Boolean? = null,
)

@Immutable
@Serializable
data class WorkspaceDiffResult(
    val repository: String? = null,
    val patch: String = "",
    val untracked: List<String>? = null,
    val files: List<WorkspaceDiffFile>? = null,
    val singleFile: Boolean? = null,
)

@Immutable
@Serializable
data class TurnReviewGroup(
    val root: RootId,
    val available: Boolean? = null,
    val truncated: Boolean? = null,
    val files: List<WorkspaceDiffFile>? = null,
    val error: String? = null,
) {
    @Serializable
    data class RootId(val id: String)
}

@Immutable
@Serializable
data class TurnPatchSummary(
    val root: TurnReviewGroup.RootId,
    val reported: Boolean = false,
    val files: List<WorkspaceDiffFile>? = null,
    val error: String? = null,
)

@Immutable
@Serializable
data class TurnReviewResponse(
    val runId: String = "",
    val turnDiff: TurnPatchSummary? = null,
    val changes: List<TurnReviewGroup> = emptyList(),
)

@Immutable
@Serializable
data class WorkspaceGitCommit(
    val hash: String,
    val subject: String = "",
    val committedAt: String? = null,
) {
    val shortHash: String get() = hash.take(7)
}

enum class WorkspaceFileKind {
    TEXT, MARKDOWN, HTML, SVG, IMAGE, EXTERNAL;

    companion object {
        fun classify(path: String): WorkspaceFileKind {
            val ext = path.substringAfterLast('.', "").lowercase()
            return when (ext) {
                "md", "markdown", "mdx" -> MARKDOWN
                "html", "htm" -> HTML
                "svg" -> SVG
                "png", "jpg", "jpeg", "gif", "webp", "heic", "heif", "bmp", "ico", "tiff", "tif" -> IMAGE
                "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "rtf",
                "mp3", "wav", "m4a", "mp4", "mov", "m4v", "zip", "tar", "gz", "apk" -> EXTERNAL
                else -> TEXT
            }
        }
    }
}

@Immutable
sealed interface InitialWorkspaceDestination {
    data class File(
        val root: WorkspaceRoot,
        val path: String,
        val highlightLine: Int? = null,
        val preferHtmlPreview: Boolean = false,
    ) : InitialWorkspaceDestination

    data class Directory(
        val root: WorkspaceRoot,
        val path: String,
    ) : InitialWorkspaceDestination

    data class HostFile(
        val path: String,
        val highlightLine: Int? = null,
        val preferHtmlPreview: Boolean = false,
    ) : InitialWorkspaceDestination

    data class HostDirectory(
        val path: String,
    ) : InitialWorkspaceDestination
}

object WorkspaceAPI {
    private fun enc(value: String): String = URLEncoder.encode(value, "UTF-8").replace("+", "%20")

    fun agentPath(
        device: String,
        agent: String,
        resource: String,
        query: List<Pair<String, String>> = emptyList(),
        sessionId: String? = null,
    ): String {
        val base = "/api/nodes/${enc(device)}/agents/${enc(agent)}/$resource"
        val items = buildList {
            addAll(query)
            if (!sessionId.isNullOrBlank() && query.none { it.first == "sessionId" }) {
                add("sessionId" to sessionId)
            }
        }
        if (items.isEmpty()) return base
        val qs = items.joinToString("&") { (k, v) -> "${enc(k)}=${enc(v)}" }
        return "$base?$qs"
    }

    fun rawFileBinaryPath(
        device: String,
        agent: String,
        rootId: String,
        path: String,
        sessionId: String? = null,
    ): String =
        agentPath(device, agent, "file", listOf("root" to rootId, "path" to path, "raw" to "true"), sessionId)

    fun hostFilePath(device: String, path: String): String =
        "/api/nodes/${enc(device)}/host-file?path=${enc(path)}"

    fun hostFilesPath(device: String, path: String): String =
        "/api/nodes/${enc(device)}/host-files?path=${enc(path)}"

    fun rawHostFileBinaryPath(device: String, path: String): String =
        "/api/nodes/${enc(device)}/host-file?path=${enc(path)}&raw=true"

    fun runPreviewBinaryPath(device: String, runId: String, kind: String, path: String): String =
        "/api/nodes/${enc(device)}/runs/${enc(runId)}/preview?kind=${enc(kind)}&path=${enc(path)}"

    suspend fun fetchRoots(device: String, agent: String): Pair<List<WorkspaceRoot>, String?> {
        val index = LeverBridge.request<PeerIndex>("GET", "/api/nodes/${enc(device)}/overview")
        val match = index.agents.orEmpty().firstOrNull { it.id == agent }
        return match?.profile?.roots.orEmpty() to match?.profile?.primaryRootId
    }
}

// MARK: - Unified Diff Parser (Pure Kotlin, JVM-testable)

enum class DiffLineKind { HEADER, HUNK, CONTEXT, ADD, DELETE, META }

@Immutable
data class ParsedDiffLine(
    val kind: DiffLineKind,
    val oldLine: Int? = null,
    val newLine: Int? = null,
    val text: String,
)

object UnifiedDiffParser {
    private val hunkRegex = Regex("^@@ -(\\d+)(?:,\\d+)? \\+(\\d+)(?:,\\d+)? @@.*")

    fun parse(patch: String): List<ParsedDiffLine> {
        if (patch.isBlank()) return emptyList()
        val out = mutableListOf<ParsedDiffLine>()
        var oldNum = 0
        var newNum = 0
        for (raw in patch.lineSequence()) {
            when {
                raw.startsWith("diff --git ") || raw.startsWith("--- ") || raw.startsWith("+++ ") -> {
                    out.add(ParsedDiffLine(DiffLineKind.HEADER, text = raw))
                }
                raw.startsWith("@@") -> {
                    val m = hunkRegex.matchEntire(raw)
                    if (m != null) {
                        oldNum = m.groupValues[1].toIntOrNull() ?: 1
                        newNum = m.groupValues[2].toIntOrNull() ?: 1
                    }
                    out.add(ParsedDiffLine(DiffLineKind.HUNK, text = raw))
                }
                raw.startsWith("+") -> {
                    out.add(ParsedDiffLine(DiffLineKind.ADD, oldLine = null, newLine = newNum++, text = raw.drop(1)))
                }
                raw.startsWith("-") -> {
                    out.add(ParsedDiffLine(DiffLineKind.DELETE, oldLine = oldNum++, newLine = null, text = raw.drop(1)))
                }
                raw.startsWith(" ") -> {
                    out.add(ParsedDiffLine(DiffLineKind.CONTEXT, oldLine = oldNum++, newLine = newNum++, text = raw.drop(1)))
                }
                else -> {
                    out.add(ParsedDiffLine(DiffLineKind.META, text = raw))
                }
            }
        }
        return out
    }
}
