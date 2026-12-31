package app.lever.mobile.model

import androidx.compose.runtime.Immutable
import app.lever.mobile.i18n.L
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap
import kotlin.math.floor

val LeverJson: Json = Json {
    ignoreUnknownKeys = true
    encodeDefaults = true
    explicitNulls = false
    isLenient = true
    coerceInputValues = true
}

// MARK: - Core Status & Account

@Immutable
@Serializable
data class CoreStatus(
    val paired: Boolean = false,
    val demo: Boolean? = null,
    val direct: Boolean? = null,
    val hostName: String? = null,
    val hostPlatform: String? = null,
    val origin: String? = null,
    val hubId: String? = null,
    val spaceId: String? = null,
    val deviceId: String? = null,
    val userId: String? = null,
    val pushEnabled: Boolean? = null,
    val directPeerIds: List<String>? = null,
    val lanOnlyPeerIds: List<String>? = null,
    val cloudPeerIds: List<String>? = null,
)

@Immutable
@Serializable
data class DirectPeerEndpoint(
    val nodeId: String,
    val hostName: String = "",
    val hostPlatform: String = "",
    val lanAddr: String? = null,
    val lanAddrs: List<String>? = null,
    val cloudManaged: Boolean? = null,
    val accessMode: String? = null,
    val route: String? = null,
    val relayNodeId: String? = null,
    val relayRegion: String? = null,
    val lastRoute: String? = null,
    val disconnectStage: String? = null,
    val disconnectReason: String? = null,
) {
    val relayDisplayLabel: String?
        get() = relayNodeId?.trim()?.takeIf { it.isNotEmpty() }
            ?: relayRegion?.trim()?.takeIf { it.isNotEmpty() }

    val savedAddresses: List<String>
        get() {
            val out = mutableListOf<String>()
            lanAddr?.takeIf { it.isNotEmpty() }?.let { out.add(it) }
            lanAddrs.orEmpty().forEach { if (it.isNotEmpty() && it !in out) out.add(it) }
            return out
        }
}

@Serializable
data class DirectReconnectResult(
    val nodeId: String,
    val lanAddr: String = "",
    val lanAddrs: List<String> = emptyList(),
    val device: DeviceInfo,
)

@Immutable
@Serializable
data class RemoteIdentity(
    val id: String = "",
    val publicKey: String? = null,
)

@Immutable
@Serializable
data class SpaceInfo(
    val id: String,
    val name: String = "",
    val kind: String = "personal",
)

@Immutable
@Serializable
data class AccountInfo(
    val hub: RemoteIdentity = RemoteIdentity(),
    val userId: String = "",
    val spaces: List<SpaceInfo> = emptyList(),
    val deviceId: String? = null,
    val origin: String? = null,
)

@Immutable
@Serializable
data class AdminBrowseRoot(
    val id: String,
    val name: String,
)

@Immutable
@Serializable
data class PeerNodeInfo(
    val protocolVersion: Int = 0,
    val minCompatibleProtocol: Int = 0,
    val features: List<String> = emptyList(),
    val accessLevel: String = "none",
    val cacheEpoch: String? = null,
    val draining: Boolean? = null,
    val readOnlyFs: Boolean? = null,
    val browseRoots: List<AdminBrowseRoot>? = null,
    val delegationEnabled: Boolean? = null,
    val leverVersion: String? = null,
    val nodeId: String? = null,
    val name: String? = null,
    val platform: String? = null,
) {
    val supportsChat: Boolean get() = minCompatibleProtocol <= 1 && protocolVersion >= 1 && "peer_v1" in features
    val supportsAgentManage: Boolean get() = supportsChat && "agent_manage_v1" in features && accessLevel == "admin"
    val supportsDelegation: Boolean get() = supportsChat && "delegation_v1" in features
    val supportsUsage: Boolean get() = supportsChat && "usage_v1" in features
    val supportsModelRefresh: Boolean get() = supportsChat && "model_refresh_v1" in features
    val supportsWorks: Boolean get() = supportsChat && "works_v1" in features
    val supportsAutomations: Boolean get() = supportsChat && "automations_v1" in features
    val supportsSyncV2: Boolean get() = supportsChat && "sync_v2" in features
    val supportsHostFiles: Boolean get() = "host_files_v1" in features
}

@Immutable
@Serializable
data class DeviceInfo(
    val id: String,
    val spaceId: String = "",
    val name: String = "",
    val role: String = "",
    val platform: String = "",
    val online: Boolean = false,
    val desktopActive: Boolean? = null,
    val draining: Boolean = false,
    val revoked: Boolean = false,
    val lastSeen: Long = 0L,
    val version: Long = 0L,
    val route: String? = null,
    val rttMs: Long? = null,
    val relayNodeId: String? = null,
    val relayRegion: String? = null,
    val accessMode: String? = null,
    val cloudManaged: Boolean? = null,
    val lastRoute: String? = null,
    val disconnectStage: String? = null,
    val disconnectReason: String? = null,
    val node: PeerNodeInfo? = null,
) {
    val isDesktopActive: Boolean get() = online && desktopActive == true
    val supportsHostFiles: Boolean get() = node?.supportsHostFiles == true
    val relayDisplayLabel: String?
        get() = relayNodeId?.trim()?.takeIf { it.isNotEmpty() }
            ?: relayRegion?.trim()?.takeIf { it.isNotEmpty() }
}

// MARK: - Archive Wire Contract

@Immutable
@Serializable
data class AvatarSource(
    val kind: String,
    val value: String? = null,
    val color: String? = null,
)

@Immutable
@Serializable
data class AvatarSpec(
    val kind: String,
    val value: String? = null,
    val color: String? = null,
    val source: AvatarSource? = null,
)

@Immutable
@Serializable
data class ModelOption(
    val id: String,
    val name: String? = null,
    val images: Boolean? = null,
    val description: String? = null,
    val resolvedModel: String? = null,
    val efforts: List<String>? = null,
    val defaultEffort: String? = null,
    val fast: Boolean? = null,
    val speeds: List<String>? = null,
) {
    val availableSpeeds: List<String>
        get() {
            val raw = if (!speeds.isNullOrEmpty()) speeds else if (fast == true) listOf("fast") else emptyList()
            val out = mutableListOf<String>()
            if ("fast" in raw || "priority" in raw) out.add("fast")
            if ("ultrafast" in raw) out.add("ultrafast")
            return out
        }

    val displayName: String get() = name?.takeIf { it.isNotEmpty() } ?: id
    val compactDisplayName: String get() = compactModelDisplayName(displayName)
    val subtitleText: String?
        get() = when {
            !resolvedModel.isNullOrEmpty() && !resolvedModel.equals(displayName, ignoreCase = true) -> resolvedModel
            !description.isNullOrEmpty() -> description
            else -> null
        }
}

@Immutable
@Serializable
data class ModelSelection(
    val provider: String? = null,
    val model: String? = null,
    val effort: String? = null,
    val fast: Boolean? = null,
    val speed: String? = null,
    val permission: String? = null,
)

@Immutable
object AttachmentLimits {
    const val MAX_FILE_BYTES: Long = 200L shl 20
    const val MAX_TOTAL_BYTES: Long = 400L shl 20
    const val MAX_IMAGE_BYTES: Long = 5L shl 20
    const val MAX_IMAGE_TOTAL_BYTES: Long = 20L shl 20
    const val MAX_OFFLINE_BYTES: Long = 20L shl 20
    const val MAX_COUNT: Int = 8

    val VIDEO_EXTENSIONS: Set<String> = setOf("avi", "m4v", "mkv", "mov", "mp4", "ogv", "webm")
    val IMAGE_EXTENSIONS: Set<String> = setOf("png", "jpg", "jpeg", "webp", "gif", "heic", "heif", "bmp", "avif")

    fun isVideo(mediaType: String?, fileName: String): Boolean {
        val raw = mediaType?.trim()?.lowercase().orEmpty()
        if (raw.isNotEmpty()) {
            val base = raw.substringBefore(';').trim()
            if (base == "video/mp2t" || base == "video/vnd.dlna.mpeg-tts") return false
            if (base.startsWith("video/")) return true
            if (base != "application/octet-stream") return false
        }
        val ext = fileName.substringAfterLast('.', "").lowercase()
        return ext in VIDEO_EXTENSIONS
    }

    fun isImage(mediaType: String?, fileName: String): Boolean {
        val raw = mediaType?.trim()?.lowercase().orEmpty()
        if (raw.isNotEmpty()) {
            val base = raw.substringBefore(';').trim()
            if (base.startsWith("image/")) return true
            if (base != "application/octet-stream") return false
        }
        val ext = fileName.substringAfterLast('.', "").lowercase()
        return ext in IMAGE_EXTENSIONS
    }
}

@Serializable
data class AttachmentRef(
    val id: String,
    val name: String,
    val mediaType: String? = null,
    val size: Long? = null,
) {
    val isImage: Boolean get() = mediaType.orEmpty().startsWith("image/")
    val isVideo: Boolean get() = AttachmentLimits.isVideo(mediaType, name)
}

@Serializable
data class AttachmentUploadRequest(
    val chatId: String? = null,
    val agentId: String? = null,
    val name: String,
    val data: String,
)

@Serializable
data class NativeUploadRequest(
    val pendingUploadId: String?,
    val transferId: String,
    val deviceId: String,
    val chatId: String,
    val agentId: String,
    val name: String,
    val path: String,
)

@Serializable
data class NativeDownloadRequest(
    val transferId: String,
    val deviceId: String,
    val attachmentId: String,
    val destPath: String,
)

@Serializable
data class NativeDownloadResult(
    val path: String,
    val contentType: String = "application/octet-stream",
    val size: Long = 0L,
)

@Serializable
data class TransferProgressEvent(
    val transferId: String,
    val direction: String,
    val done: Long,
    val total: Long,
)

@Immutable
@Serializable
data class TerminalSnippet(
    val terminalId: String? = null,
    val cwd: String? = null,
    val command: String? = null,
    val exitCode: Int? = null,
    val text: String,
    val lines: Int? = null,
    val truncated: Boolean? = null,
    val sensitiveHint: Boolean? = null,
)

@Immutable
@Serializable
data class SecretReference(
    val id: String,
    val source: String? = null,
    val hint: String? = null,
    val provider: String? = null,
    val expiresAt: String? = null,
    val revoked: Boolean? = null,
)

@Serializable
data class CreateEphemeralSecretRequest(
    val chatId: String? = null,
    val sessionId: String? = null,
    val name: String? = null,
    val source: String? = null,
    val value: String,
)

@Immutable
@Serializable
data class OnePasswordProviderConfig(
    val enabled: Boolean = false,
    val mode: String? = null,
    val account: String? = null,
    val connectHost: String? = null,
    val hasServiceAccountToken: Boolean? = null,
    val hasConnectToken: Boolean? = null,
)

@Immutable
@Serializable
data class OnePasswordProviderStatus(
    val cliInstalled: Boolean = false,
    val cliVersion: String? = null,
    val ready: Boolean = false,
    val locked: Boolean? = null,
    val account: String? = null,
    val message: String? = null,
)

@Immutable
@Serializable
data class SecretProvidersConfig(
    val onePassword: OnePasswordProviderConfig? = null,
)

@Immutable
@Serializable
data class SecretProvidersResponse(
    val config: SecretProvidersConfig = SecretProvidersConfig(),
    val onePassword: OnePasswordProviderStatus = OnePasswordProviderStatus(),
)

@Immutable
@Serializable
data class MessageReference(
    val kind: String,
    val name: String,
    @SerialName("id") val refId: String? = null,
    val path: String? = null,
    val provider: String? = null,
    val description: String? = null,
    val argumentHint: String? = null,
    val start: Int? = null,
    val end: Int? = null,
    val deviceId: String? = null,
    val deviceName: String? = null,
    val terminal: TerminalSnippet? = null,
    val secret: SecretReference? = null,
) {
    val stableId: String
        get() = when {
            kind == "terminalOutput" -> "$kind:${terminal?.terminalId ?: name}:${terminal?.text?.hashCode() ?: 0}"
            !deviceId.isNullOrEmpty() -> "$kind:$deviceId:${refId ?: path ?: name}"
            else -> "$kind:${refId ?: path ?: name}"
        }
}

@Immutable
@Serializable
data class PersistedDraftAttachment(
    val id: String,
    val fileName: String,
    val isImage: Boolean,
    val uploaded: AttachmentRef,
)

@Immutable
@Serializable
data class ComposerDraft(
    val text: String = "",
    val composeNewTopic: Boolean = false,
    val side: Boolean = false,
    val workingCopyId: String? = null,
    val references: List<MessageReference> = emptyList(),
    val attachments: List<PersistedDraftAttachment> = emptyList(),
    val afterRunIds: List<String>? = null,
    val updatedAt: Double = 0.0,
) {
    val hasInput: Boolean
        get() = text.trim().isNotEmpty() || attachments.isNotEmpty() || references.isNotEmpty() || side

    val previewText: String
        get() {
            val normalized = text.replace(Regex("\\s+"), " ").trim()
            if (normalized.isNotEmpty()) {
                return if (normalized.length <= 120) normalized else normalized.take(120) + "…"
            }
            if (attachments.isNotEmpty()) {
                return if (attachments.size == 1) {
                    L("附件：${attachments[0].fileName}", "Attachment: ${attachments[0].fileName}")
                } else {
                    L("${attachments.size} 个附件", "${attachments.size} attachments")
                }
            }
            references.firstOrNull()?.let { ref ->
                val prefix = if (ref.kind == "skill") "$" else "@"
                return "$prefix${ref.name}"
            }
            return ""
        }
}

@Immutable
data class SideCommandMatch(
    val matched: Boolean,
    val hasDelimiter: Boolean,
    val text: String,
)

object SideCommandParser {
    private val nonSettledStatuses = setOf(
        "queued",
        "steering",
        "steered",
        "cancelled",
        "starting",
        "running",
        "waiting_user",
        "cancelling",
    )

    private val pattern = Regex("^[ \\t]*/side(?:([ \\t\\r\\n]+)|$)", RegexOption.IGNORE_CASE)

    fun isSettledHistoryStatus(status: String?): Boolean {
        val trimmed = status?.trim().orEmpty()
        return trimmed.isNotEmpty() && trimmed !in nonSettledStatuses
    }

    fun extract(raw: String): SideCommandMatch {
        val match = pattern.find(raw) ?: return SideCommandMatch(
            matched = false,
            hasDelimiter = false,
            text = raw,
        )
        return SideCommandMatch(
            matched = true,
            hasDelimiter = match.groupValues[1].isNotEmpty(),
            text = raw.substring(match.range.last + 1),
        )
    }
}

@Immutable
@Serializable
data class SlashCommandOption(
    val name: String,
    val description: String? = null,
    val argumentHint: String? = null,
)

@Immutable
@Serializable
data class ProviderCapabilities(
    val steering: Boolean? = null,
    val images: Boolean? = null,
    val files: Boolean? = null,
    val mcp: Boolean? = null,
    val skills: Boolean? = null,
    val resume: Boolean? = null,
    val fork: Boolean? = null,
    val forkTurn: Boolean? = null,
)

@Immutable
@Serializable
data class PermissionOption(
    val id: String,
    val name: String? = null,
    val description: String? = null,
    val mode: String? = null,
    val nextTurnOnly: Boolean? = null,
)

@Immutable
@Serializable
data class ProviderCatalog(
    val id: String,
    val name: String,
    val type: String = "",
    val pluginId: String? = null,
    val models: List<ModelOption>? = null,
    val commands: List<SlashCommandOption>? = null,
    val capabilities: ProviderCapabilities? = null,
    val permissions: List<PermissionOption>? = null,
    val legacyPermissions: List<PermissionOption>? = null,
    val defaultPermission: String? = null,
    val policyPermissions: Map<String, String>? = null,
)

@Immutable
@Serializable
data class ComposerMeta(
    val providers: List<ProviderCatalog> = emptyList(),
    val starredModels: Map<String, List<String>> = emptyMap(),
    val skills: List<MessageReference> = emptyList(),
    val providerErrors: Map<String, String>? = null,
)

@Immutable
@Serializable
data class DirectoryGroup(
    val id: String,
    val name: String,
    val state: String? = null,
)

@Immutable
@Serializable
data class WorkspaceRoot(
    val id: String,
    val path: String,
) {
    val isHost: Boolean get() = id == HOST_ID

    val displayName: String
        get() {
            if (path == "/" || path == "~") return path
            val trimmed = path.trim('/')
            val last = trimmed.substringAfterLast('/', "")
            return when {
                last.isNotEmpty() -> last
                path.isNotEmpty() -> path
                else -> id
            }
        }

    companion object {
        const val HOST_ID = "__lever_host__"

        fun host(path: String): WorkspaceRoot = WorkspaceRoot(id = HOST_ID, path = path)
    }
}

@Immutable
@Serializable
data class CitationSource(
    val title: String? = null,
    val url: String,
)

@Immutable
@Serializable
data class Citation(
    val offset: Int = 0,
    val sources: List<CitationSource> = emptyList(),
)

@Immutable
@Serializable
data class RunItemMessage(
    val id: String = "",
    val input: String = "",
    val attachments: List<AttachmentRef>? = null,
    val references: List<MessageReference>? = null,
    val createdAt: String? = null,
)

@Immutable
@Serializable
data class SubagentActivity(
    val model: String? = null,
    val prompt: String? = null,
    val progress: String? = null,
    val startedAt: String? = null,
    val finishedAt: String? = null,
)

@Immutable
@Serializable
data class RunItemImageFile(
    val path: String = "",
    val name: String? = null,
)

@Immutable
@Serializable
data class RunItem(
    val id: String = "",
    val kind: String = "",
    val phase: String? = null,
    val title: String? = null,
    val text: String? = null,
    val truncated: Boolean? = null,
    val status: String? = null,
    val message: RunItemMessage? = null,
    val subagent: SubagentActivity? = null,
    val citations: List<Citation>? = null,
    val imageFiles: List<RunItemImageFile>? = null,
    val detailIds: List<String>? = null,
) {
    val isFinalPhase: Boolean
        get() = phase == "final"

    val displayText: String
        get() = text?.takeIf { it.isNotBlank() } ?: message?.input.orEmpty()

    val displayAttachments: List<AttachmentRef>
        get() = message?.attachments.orEmpty()

    fun isRetainedCompletedText(continued: Boolean): Boolean {
        if (kind != "text" || displayText.isBlank()) return false
        if (continued || isFinalPhase) return true
        return !isCollapsibleCompletedNarration()
    }

    fun isCollapsibleCompletedNarration(): Boolean {
        if (isFinalPhase || !citations.isNullOrEmpty() || !imageFiles.isNullOrEmpty() || displayAttachments.isNotEmpty()) {
            return false
        }
        val trimmed = displayText.trim()
        if (trimmed.isEmpty()) return true
        if (trimmed.codePointCount(0, trimmed.length) > SHORT_NARRATION_MAX_RUNES) return false
        if (trimmed.contains(INLINE_VISUALIZATION_MARKER)) return false

        val normalized = trimmed.replace("\r\n", "\n").replace('\r', '\n')
        var listItems = 0
        var sawNonBlank = false
        var sawBlankAfterNonBlank = false
        for (rawLine in normalized.split('\n')) {
            val line = rawLine.trim()
            if (line.isEmpty()) {
                if (sawNonBlank) sawBlankAfterNonBlank = true
                continue
            }
            if (sawBlankAfterNonBlank) return false
            sawNonBlank = true

            if (hasMarkdownImageSyntax(line) ||
                isMarkdownHeadingLine(line) ||
                isMarkdownCodeFenceLine(line) ||
                isMarkdownTableRowLine(line) ||
                isMarkdownBlockquoteLine(line)
            ) {
                return false
            }
            if (isMarkdownListItemLine(line)) {
                listItems += 1
                if (listItems >= 2) return false
            }
        }
        return true
    }

    companion object {
        const val SHORT_NARRATION_MAX_RUNES = 160
        private const val INLINE_VISUALIZATION_MARKER = "\uE200visualize\uE202"

        private fun hasMarkdownImageSyntax(line: String): Boolean {
            var rest = line
            while (true) {
                val start = rest.indexOf("![")
                if (start < 0) return false
                val afterAlt = rest.substring(start + 2)
                val mid = afterAlt.indexOf("](")
                if (mid < 0) return false
                if (afterAlt.indexOf(')', mid + 2) >= 0) return true
                rest = afterAlt
            }
        }

        private fun isMarkdownHeadingLine(line: String): Boolean {
            var hashes = 0
            while (hashes < line.length && hashes < 6 && line[hashes] == '#') {
                hashes++
            }
            if (hashes == 0 || hashes >= line.length) return false
            if (line[hashes] != ' ' && line[hashes] != '\t') return false
            return line.substring(hashes + 1).isNotBlank()
        }

        private fun isMarkdownCodeFenceLine(line: String): Boolean {
            return line.startsWith("```") || line.startsWith("~~~")
        }

        private fun isMarkdownTableRowLine(line: String): Boolean {
            if (line.length < 3 || !line.startsWith('|') || !line.endsWith('|')) return false
            var pipes = 0
            for (ch in line) {
                if (ch == '|') {
                    pipes++
                    if (pipes >= 3) return true
                }
            }
            return false
        }

        private fun isMarkdownBlockquoteLine(line: String): Boolean {
            if (line.length < 2 || line[0] != '>') return false
            if (line[1] != ' ' && line[1] != '\t') return false
            return line.substring(2).isNotBlank()
        }

        private fun isMarkdownListItemLine(line: String): Boolean {
            if (line.length >= 2 &&
                (line[0] == '-' || line[0] == '*' || line[0] == '+') &&
                (line[1] == ' ' || line[1] == '\t')
            ) {
                return line.substring(2).isNotBlank()
            }
            var digits = 0
            while (digits < line.length && line[digits] in '0'..'9') {
                digits++
            }
            if (digits == 0 || digits + 1 >= line.length) return false
            if (line[digits] != '.' && line[digits] != ')') return false
            if (line[digits + 1] != ' ' && line[digits + 1] != '\t') return false
            return line.substring(digits + 2).isNotBlank()
        }
    }
}

@Immutable
@Serializable
data class RunDependency(
    val runId: String,
    val sessionId: String = "",
    val chatId: String = "",
    val agentId: String = "",
    val topic: Boolean? = null,
    val title: String = "",
    val status: String = "",
    val blocked: Boolean? = null,
)

@Immutable
@Serializable
data class ComparisonOrigin(
    val id: String,
    val chatId: String = "",
    val modelName: String? = null,
    val slotIndex: Int? = null,
    val isolated: Boolean? = null,
)

@Immutable
@Serializable
data class ComparisonDecision(
    val status: String = "",
    val winnerSessionId: String? = null,
    val strategy: String? = null,
    val decidedAt: String? = null,
    val cleanedWorktrees: Int? = null,
)

@Immutable
@Serializable
data class ComparisonRecord(
    val id: String,
    val chatId: String = "",
    val sequence: Long = 0L,
    val sessionIds: List<String> = emptyList(),
    val message: RunItemMessage = RunItemMessage(),
    val mode: String? = null,
    val decision: ComparisonDecision? = null,
)

@Immutable
@Serializable
data class ComparisonAdoptPreflight(
    val comparisonId: String = "",
    val sessionId: String = "",
    val canApplyToBase: Boolean = false,
    val applyBlocker: String? = null,
    val canKeepWorktree: Boolean = false,
    val keepBlocker: String? = null,
    val recommendedAction: String = "",
    val hasChanges: Boolean = false,
    val filesChanged: Int? = null,
    val fastForward: Boolean? = null,
)

@Serializable
data class ComparisonAdoptBody(
    val sessionId: String,
    val strategy: String? = null,
)

@Immutable
data class ComparisonResultItem(
    val session: ArchiveRecord,
    val run: ArchiveRecord,
    val requests: List<ArchiveRecord> = emptyList(),
    val workingCopyState: String? = null,
    val workingCopyError: String? = null,
)

@Serializable
data class PeerComparisonResponse(
    val results: List<Item> = emptyList(),
    val requests: List<PeerHistory.Request>? = null,
) {
    @Serializable
    data class Item(
        val session: PeerIndex.Session,
        val run: PeerHistory.Run,
        val workingCopyState: String? = null,
        val workingCopyError: String? = null,
    )
}

@Immutable
@Serializable
data class FileStat(
    val name: String,
    val additions: Int = 0,
    val deletions: Int = 0,
)

@Immutable
@Serializable
data class DiffSummary(
    val files: Int? = null,
    val additions: Int? = null,
    val deletions: Int? = null,
)

@Immutable
@Serializable
data class CreatedAgentRef(
    val agentId: String,
    val name: String,
    val requestKey: String? = null,
)

@Immutable
@Serializable
data class CreatedTopicRef(
    val sessionId: String,
    val chatId: String = "",
    val title: String,
    val requestKey: String? = null,
) {
    val stableId: String get() = "$sessionId:${requestKey ?: title}"
}

@Immutable
@Serializable
data class TopicOpening(
    val brief: String = "",
    val originRunId: String? = null,
    val originSessionId: String? = null,
    val originTopic: Boolean? = null,
    val autoCreated: Boolean = false,
) {
    val trimmedBrief: String get() = brief.trim()
}

@Immutable
@Serializable
data class SessionHandoff(
    val sessionId: String = "",
    val kind: String = "",
    val upToSequence: Long = 0L,
    val upToRunId: String? = null,
    val mode: String? = null,
    val turnCount: Int? = null,
)

@Serializable
data class ForkSessionInput(
    val upToRunId: String? = null,
    val workingCopyId: String? = null,
)

@Serializable
data class ForkSessionViewResponse(
    val session: PeerIndex.Session,
)

@Serializable
data class InheritedRunsResponse(
    val runs: List<PeerHistory.Run> = emptyList(),
    val total: Int = 0,
    val truncated: Boolean? = null,
)

@Immutable
@Serializable
data class ContextReset(
    val id: String = "",
    val epoch: Int = 0,
    val mode: String = "summary", // "summary" | "clear"
    val trigger: String = "manual", // "manual" | "idle"
    val afterSequence: Long = 0L,
    val summary: String? = null,
    val bullets: List<String>? = null,
    val createdAt: String = "",
    val undoneAt: String? = null,
) {
    val isUndone: Boolean get() = !undoneAt.isNullOrBlank()
    val isClear: Boolean get() = mode == "clear"
    val isIdle: Boolean get() = trigger == "idle"
    val canBeUndone: Boolean get() = !isUndone && !isIdle
}

@Serializable
data class ContextResetInput(
    val mode: String = "summary",
    val expectEpoch: Int? = null,
)

@Serializable
data class ContextResetResult(
    val session: PeerIndex.Session? = null,
    val reset: ContextReset? = null,
)

@Serializable
data class UndoContextResetInput(
    val resetId: String,
)

@Immutable
@Serializable
data class DelegationRuleSpec(
    val deviceId: String? = null,
    val agentId: String,
    val confirm: Boolean = false,
)

@Immutable
@Serializable
data class PermissionSettingsSpec(
    val defaultMode: String = "auto",
    val needsSetup: Boolean? = null,
) {
    val isYOLO: Boolean get() = defaultMode == "yolo"
}

@Immutable
@Serializable
data class DelegationSettingsSpec(
    val defaultPolicy: String = "none",
    val maxDepth: Int? = null,
    val maxConcurrent: Int? = null,
    val visibility: String? = null,
    val chatMode: String? = null,
    val waitMode: String? = null,
) {
    val effectiveVisibility: String
        get() = when (visibility) {
            "silent", "running", "always" -> visibility
            else -> "silent"
        }
}

@Immutable
@Serializable
data class SharedScopeSpec(
    val hubId: String? = null,
    val spaceId: String? = null,
)

@Immutable
@Serializable
data class DelegationSenderSpec(
    val deviceId: String? = null,
    val deviceName: String? = null,
    val agentId: String = "",
    val agentName: String? = null,
) {
    val displayLabel: String
        get() {
            val a = agentName?.takeIf { it.isNotEmpty() } ?: L("协作 Agent", "Collaborating Agent")
            return if (!deviceName.isNullOrEmpty()) "$a · $deviceName" else a
        }
}

@Immutable
@Serializable
data class DelegationTargetSpec(
    val subagent: Boolean = false,
    val delegationId: String? = null,
    val remoteRowId: String? = null,
    val turn: Int? = null,
    val provider: String? = null,
    val model: String? = null,
    val status: String? = null,
    val summary: String? = null,
    val receiptCompletedAt: String? = null,
    val remoteRequests: List<PeerHistory.Request>? = null,
    val chatId: String = "",
    val sessionId: String = "",
    val runId: String = "",
    val topic: Boolean? = null,
    val hubId: String? = null,
    val spaceId: String? = null,
    val deviceId: String? = null,
    val deviceName: String? = null,
    val agentId: String = "",
    val agentName: String? = null,
    val title: String = "",
) {
    val isRemote: Boolean
        get() = !deviceId.isNullOrEmpty() || !remoteRowId.isNullOrEmpty()

    val isBackgroundTopic: Boolean
        get() = !isRemote && !subagent && topic == true && sessionId.isNotEmpty() && delegationId == sessionId
}

@Immutable
@Serializable
data class DelegationReceiptSpec(
    val subagentModel: String? = null,
    val delegationId: String = "",
    val hubId: String? = null,
    val spaceId: String? = null,
    val deviceId: String? = null,
    val deviceName: String? = null,
    val agentId: String = "",
    val agentName: String = "",
    val chatId: String = "",
    val sessionId: String = "",
    val topic: Boolean? = null,
    val runId: String = "",
    val turn: Int? = null,
    val status: String = "",
    val title: String? = null,
    val summary: String? = null,
    val error: String? = null,
)

@Serializable
data class ModelTargetSpec(val provider: String, val model: String)

@Serializable
data class PeerAgentProfilePatch(
    // null omits this PATCH field, JsonNull explicitly resets a saved model.
    val backgroundTopicModel: JsonElement? = null,
    val subagentModel: JsonElement? = null,
    val description: String? = null,
    val instructions: String? = null,
    val provider: String? = null,
    val model: String? = null,
    val effort: String? = null,
    val fast: Boolean? = null,
    val speed: String? = null,
    val permission: String? = null,
    val projectId: String? = null,
    val roots: List<WorkspaceRoot>? = null,
    val primaryRootId: String? = null,
    val skills: List<String>? = null,
    val disabledSkills: List<String>? = null,
    val delegationPolicy: String? = null,
    val delegations: List<DelegationRuleSpec>? = null,
    val acceptDelegations: Boolean? = null,
    val allowRemoteDelegation: Boolean? = null,
    val maxDelegationDepth: Int? = null,
    val delegationWaitMode: String? = null,
    val memoryEnabled: Boolean? = null,
    val memoryIsolateExternal: Boolean? = null,
    val disableNativeMemory: Boolean? = null,
)

@Serializable
data class MemorySuggestionItem(
    val id: String,
    val action: String = "add",
    val text: String = "",
    val oldText: String? = null,
    val reason: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val sessionTitle: String? = null,
    val runId: String? = null,
    val createdAt: String = "",
)

@Serializable
data class MemoryAutoUpdateItem(
    val runId: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val updatedAt: String = "",
    val previousContent: String = "",
    val addedLines: List<String>? = null,
    val removedLines: List<String>? = null,
)

@Serializable
data class AgentMemoryPayload(
    val content: String = "",
    val bytes: Int = 0,
    val maxBytes: Int = 8192,
    val truncated: Boolean? = null,
    val lastReviewedAt: String? = null,
    val pending: List<MemorySuggestionItem>? = null,
    val ignored: List<String>? = null,
    val lastAutoUpdate: MemoryAutoUpdateItem? = null,
)

@Serializable
data class AgentMemoryUpdateBody(
    val content: String,
)

@Serializable
data class MemorySuggestionActionBody(
    val action: String,
    val text: String? = null,
)

@Serializable
data class MemoryIgnoredRemoveBody(
    val text: String,
)

@Serializable
data class MemoryAutoUpdateActionBody(
    val action: String,
    val line: String? = null,
    val ignore: Boolean? = null,
)

@Serializable
data class PeerAgentEditBody(
    val updatedAt: String? = null,
    val avatar: AvatarSpec? = null,
    val localOnly: Boolean? = null,
    val name: String? = null,
    val archived: Boolean? = null,
    val profile: PeerAgentProfilePatch? = null,
)

@Immutable
@Serializable
data class PeerAdminChoice(
    val id: String,
    val type: String? = null,
    val capabilities: ProviderCapabilities? = null,
    val name: String = "",
    val available: Boolean? = null,
    val path: String? = null,
)

@Immutable
@Serializable
data class InstalledSkillInfo(
    val id: String,
    val name: String = "",
    val title: String? = null,
    val description: String = "",
    val path: String? = null,
    val selected: Boolean? = null,
    val disabled: Boolean? = null,
    val autoLoaded: Boolean? = null,
    val source: String? = null,
    val originKind: String? = null,
    val disableModelInvocation: Boolean? = null,
)

@Immutable
@Serializable
data class PeerAdminModelInfo(
    val id: String,
    val requiresVersion: String? = null,
    val name: String = "",
    val images: Boolean? = null,
    val description: String? = null,
    val resolvedModel: String? = null,
    val default: Boolean = false,
    val efforts: List<String> = emptyList(),
    val defaultEffort: String = "",
    val fast: Boolean? = null,
    val speeds: List<String>? = null,
) {
    fun toModelOption(): ModelOption = ModelOption(
        id = id,
        name = name.ifBlank { null },
        images = images,
        description = description,
        resolvedModel = resolvedModel,
        efforts = efforts.ifEmpty { null },
        defaultEffort = defaultEffort.ifBlank { null },
        fast = fast,
        speeds = speeds,
    )
}

@Immutable
@Serializable
data class PeerBrowseRoot(
    val id: String,
    val path: String,
)

@Immutable
@Serializable
data class PeerBrowseEntry(
    val name: String,
    val path: String = "",
    val directory: Boolean = false,
)

@Serializable
data class PeerMkdirRequest(
    val rootId: String,
    val path: String = "",
    val name: String,
)

@Immutable
@Serializable
data class PeerMkdirResponse(
    val name: String,
    val path: String,
    val relative: String = "",
)

@Immutable
@Serializable
data class PeerCreatedAgent(
    val id: String,
    val name: String = "",
)

@Immutable
@Serializable
data class RequestOption(
    val id: String,
    val name: String? = null,
    val label: String? = null,
    val description: String? = null,
    val preview: String? = null,
    val recommended: Boolean? = null,
    val allow: Boolean? = null,
) {
    val displayName: String get() = name?.takeIf { it.isNotEmpty() } ?: label.orEmpty().ifEmpty { id }
}

@Immutable
@Serializable
data class RequestQuestion(
    val id: String,
    val header: String? = null,
    val text: String = "",
    val multiple: Boolean? = null,
    val allowAttachments: Boolean = false,
    val allowCustom: Boolean? = null,
    val required: Boolean? = null,
    val initialAnswer: String? = null,
    val placeholder: String? = null,
    val inputType: String? = null,
    val secret: Boolean? = null,
    val options: List<RequestOption>? = null,
) {
    val isRequired: Boolean get() = required ?: true
    val allowsCustom: Boolean get() = allowCustom ?: true
}

@Immutable
@Serializable
data class RequestAnswer(
    val allow: Boolean = true,
    val optionId: String? = null,
    val answers: Map<String, List<String>>? = null,
    val attachmentIds: Map<String, List<String>>? = null,
)

@Immutable
@Serializable
data class RequestClarification(
    val id: String = "",
    val question: String = "",
    val answer: String? = null,
    val status: String = "pending",
    val error: String? = null,
    val createdAt: String = "",
    val answeredAt: String? = null,
)

@Immutable
@Serializable
data class MessageQuote(
    val runId: String = "",
    val role: String = "assistant",
    val author: String = "",
    val text: String = "",
)

@Immutable
@Serializable
data class ChannelTurnSpec(
    val status: String? = null,
)

@Immutable
@Serializable
data class ScriptDecisionOption(
    val id: String = "",
    val label: String = "",
    val description: String? = null,
    val style: String? = null,
)

@Immutable
@Serializable
data class ScriptDecision(
    val id: String = "",
    val ref: String? = null,
    val kind: String = "decision",
    val title: String = "",
    val body: String? = null,
    val source: String? = null,
    val options: List<ScriptDecisionOption>? = null,
    val status: String = "pending",
    val allow: Boolean? = null,
    val selected: String? = null,
    val note: String? = null,
    val createdAt: String = "",
    val answeredAt: String? = null,
    val expiresAt: String? = null,
)

@Serializable
data class ScriptDecisionAnswer(
    val allow: Boolean,
    val selected: String? = null,
    val note: String? = null,
)

@Immutable
@Serializable
data class SessionEvidence(
    val key: String,
    val kind: String? = null,
    val label: String,
    val status: String? = null,
    val summary: String? = null,
    val url: String? = null,
    val source: String? = null,
    val updatedAt: String? = null,
) {
    val effectiveStatus: String get() = status?.takeIf { it.isNotEmpty() } ?: "info"
    val effectiveKind: String get() = kind?.takeIf { it.isNotEmpty() } ?: "link"
    val isHttpUrl: Boolean
        get() {
            val raw = url?.trim().orEmpty()
            return raw.startsWith("http://", ignoreCase = true) || raw.startsWith("https://", ignoreCase = true)
        }
    val isLocalhostUrl: Boolean
        get() {
            if (!isHttpUrl) return false
            val host = runCatching { java.net.URI(url!!.trim()).host?.lowercase().orEmpty() }.getOrDefault("")
            return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "[::1]"
        }
}

@Serializable
data class SessionEvidenceInput(
    val key: String? = null,
    val kind: String? = null,
    val label: String,
    val status: String? = null,
    val summary: String? = null,
    val url: String? = null,
    val source: String? = null,
)

private val evidencePrRegex = Regex("/(?:pull|pulls|merge_requests)/(\\d+)(?:/|$)", RegexOption.IGNORE_CASE)
private val evidenceIssueRegex = Regex("/issues/(\\d+)(?:/|$)", RegexOption.IGNORE_CASE)
private val evidenceRunRegex = Regex("/actions/runs/(\\d+)(?:/|$)", RegexOption.IGNORE_CASE)
private val evidenceIpv4Regex = Regex("^(\\d{1,3}\\.){3}\\d{1,3}$")

fun deriveSessionEvidenceLabel(raw: String): String {
    fun truncate(s: String, max: Int = 36): String =
        if (s.length <= max) s else s.take(max - 1) + "…"

    val trimmed = raw.trim()
    if (trimmed.isEmpty()) return ""
    if (trimmed.startsWith("http://", ignoreCase = true) || trimmed.startsWith("https://", ignoreCase = true)) {
        val parsed = runCatching { java.net.URI(trimmed) }.getOrNull() ?: return truncate(trimmed)
        val path = parsed.rawPath.orEmpty()
        evidencePrRegex.find(path)?.groupValues?.getOrNull(1)?.let { return "PR #$it" }
        evidenceIssueRegex.find(path)?.groupValues?.getOrNull(1)?.let { return "Issue #$it" }
        evidenceRunRegex.find(path)?.groupValues?.getOrNull(1)?.let { id ->
            return "CI #${if (id.length > 4) id.takeLast(4) else id}"
        }
        val rawHost = parsed.host?.lowercase()?.removePrefix("www.").orEmpty()
        val isLocalOrIp = rawHost == "localhost" || evidenceIpv4Regex.matches(rawHost) || rawHost.contains(':')
        val host = if (isLocalOrIp && parsed.port > 0) "$rawHost:${parsed.port}" else rawHost
        val lastRaw = path.split('/').lastOrNull { it.isNotEmpty() }.orEmpty()
        val lastSeg = runCatching {
            val decoded = java.net.URLDecoder.decode(lastRaw, "UTF-8")
            if (decoded.any { it == '\r' || it == '\n' || it == '\u0000' }) lastRaw else decoded
        }.getOrDefault(lastRaw)
        if (lastSeg.isNotEmpty() && lastSeg.length <= 20 && host.isNotEmpty()) {
            val shortHost = if (!isLocalOrIp && '.' in host) host.substringBefore('.') else host
            return truncate("$shortHost / $lastSeg")
        }
        return truncate(host.ifEmpty { trimmed })
    }
    val normalized = trimmed.replace('\\', '/').trimEnd('/')
    val base = normalized.substringAfterLast('/')
    return truncate(if (base.isEmpty() || base == ".") normalized else base)
}

fun sortSessionEvidences(items: List<SessionEvidence>?): List<SessionEvidence> {
    if (items.isNullOrEmpty()) return emptyList()
    fun rank(status: String): Int = when (status) {
        "failed" -> 0
        "running" -> 1
        "pending" -> 2
        "passed" -> 3
        else -> 4
    }
    return items.sortedWith(
        compareBy<SessionEvidence> { rank(it.effectiveStatus) }
            .thenByDescending { it.updatedAt.orEmpty() },
    )
}

@Immutable
@Serializable
data class RunBackgroundTask(
    val id: String,
    val kind: String = "command",
    val title: String = "",
    val command: String? = null,
    val status: String = "running",
    val startedAt: String? = null,
    val silentSince: String? = null,
    val redirectTarget: String? = null,
    val outputPreview: String? = null,
    val canStop: Boolean? = null,
    val autoCallback: Boolean? = null,
    val detailId: String? = null,
) {
    val isActive: Boolean
        get() = status == "running" || status == "quiet"

    val isQuiet: Boolean
        get() = status == "quiet"
}

@Immutable
@Serializable
data class ArchiveRecord(
    val kind: String,
    val id: String,
    val commandId: String? = null,
    @SerialName("private") val privateFlag: Boolean? = null,
    val agentId: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val taskId: String? = null,
    val dispatchId: String? = null,
    val title: String? = null,
    val status: String? = null,
    val type: String? = null,
    val model: String? = null,
    val effort: String? = null,
    val fast: Boolean? = null,
    val speed: String? = null,
    val provider: String? = null,
    val models: List<ModelOption>? = null,
    val avatar: String? = null,
    val avatarSpec: AvatarSpec? = null,
    val description: String? = null,
    val permission: String? = null,
    val workspaceRoots: List<WorkspaceRoot>? = null,
    val primaryRootId: String? = null,
    val groups: List<DirectoryGroup>? = null,
    val attachments: List<AttachmentRef>? = null,
    val text: String? = null,
    val items: List<RunItem>? = null,
    val stepCount: Int? = null,
    val files: List<FileStat>? = null,
    val diff: DiffSummary? = null,
    val error: String? = null,
    val truncated: Boolean? = null,
    val superseded: Boolean? = null,
    val continued: Boolean? = null,
    val canSteer: Boolean? = null,
    val steerPending: Boolean? = null,
    val modelQueuePosition: Int? = null,
    val canPause: Boolean? = null,
    val pauseRequested: Boolean? = null,
    val canFinishWaiting: Boolean? = null,
    val backgroundTasks: List<RunBackgroundTask>? = null,
    val backgroundOutcome: String? = null,
    val allowApprovals: Boolean? = null,
    val permissionMutable: Boolean? = null,
    val operation: String? = null,
    val delivery: String? = null,
    val steerRunId: String? = null,
    val afterRunIds: List<String>? = null,
    val waitingOn: List<RunDependency>? = null,
    val scopePaths: List<String>? = null,
    val references: List<MessageReference>? = null,
    val comparisonId: String? = null,
    val comparison: ComparisonOrigin? = null,
    val automationId: String? = null,
    val quiet: Boolean? = null,
    val queuePaused: Boolean? = null,
    val workingCopyId: String? = null,
    val workingCopyName: String? = null,
    val answeredByUserId: String? = null,
    val unreadSequence: Long? = null,
    val readSequence: Long? = null,
    val readAt: Long? = null,
    val manualUnreadSequence: Long? = null,
    val clearedSequence: Long? = null,
    val pinnedAt: Long? = null,
    val protectedAttention: Boolean? = null,
    val syncSeq: Long? = null,
    val preview: String? = null,
    val messageAt: String? = null,
    val startedAt: String? = null,
    val finishedAt: String? = null,
    val activeStatus: String? = null,
    val pendingCount: Int? = null,
    val replyCount: Int? = null,
    val sourceRunId: String? = null,
    val sequence: Long? = null,
    val createdAt: String? = null,
    val updatedAt: String? = null,
    val questions: List<RequestQuestion>? = null,
    val options: List<RequestOption>? = null,
    val answer: RequestAnswer? = null,
    val allowOnce: RequestAnswer? = null,
    val expiresAt: String? = null,
    val autoAnswered: Boolean? = null,
    val instructions: String? = null,
    val projectId: String? = null,
    val skills: List<String>? = null,
    val disabledSkills: List<String>? = null,
    val delegationPolicy: String? = null,
    val delegations: List<DelegationRuleSpec>? = null,
    val acceptDelegations: Boolean? = null,
    val allowRemoteDelegation: Boolean? = null,
    val maxDelegationDepth: Int? = null,
    val backgroundTopicModel: ModelTargetSpec? = null,
    val subagentModel: ModelTargetSpec? = null,
    val delegationWaitMode: String? = null,
    val memoryEnabled: Boolean? = null,
    val memoryIsolateExternal: Boolean? = null,
    val disableNativeMemory: Boolean? = null,
    val localOnly: Boolean? = null,
    val archived: Boolean? = null,
    val source: String? = null,
    val channel: String? = null,
    val noteId: String? = null,
    val taskSourceId: String? = null,
    val sharedScope: SharedScopeSpec? = null,
    val delegationSender: DelegationSenderSpec? = null,
    val backgroundOnly: Boolean? = null,
    val parentRunId: String? = null,
    val localDelegation: Boolean? = null,
    val createdAgents: List<CreatedAgentRef>? = null,
    val createdTopics: List<CreatedTopicRef>? = null,
    val notifications: List<PeerScriptNotification>? = null,
    val opening: TopicOpening? = null,
    val handoffFrom: SessionHandoff? = null,
    val delegationReceipts: List<DelegationReceiptSpec>? = null,
    val delegationAgentId: String? = null,
    val subagentRuns: List<DelegationTargetSpec>? = null,
    val subagentId: String? = null,
    val evidences: List<SessionEvidence>? = null,
    val contextResets: List<ContextReset>? = null,
    val quote: MessageQuote? = null,
    val autoRetryAt: String? = null,
    val autoRetryCount: Int? = null,
    val autoRetryReason: String? = null,
    val clarifications: List<RequestClarification>? = null,
    val channelTurn: ChannelTurnSpec? = null,
    val disableWriteTools: Boolean? = null,
) {
    val sendKey: String
        get() = commandId?.takeIf { it.isNotEmpty() }?.let { "cmd:$it" } ?: id

    val isPrivate: Boolean get() = privateFlag == true

    val activeBackgroundTasks: List<RunBackgroundTask>
        get() = backgroundTasks.orEmpty().filter { it.isActive }

    val isBackgroundWaiting: Boolean
        get() = kind == "run" &&
            (status == "running" || status == "starting" || status == "waiting_user") &&
            activeBackgroundTasks.isNotEmpty()

    val hasQuietBackgroundTask: Boolean
        get() = activeBackgroundTasks.any { it.isQuiet }

    val canEditSentMessage: Boolean
        get() = kind == "run" &&
            channelTurn == null &&
            superseded != true &&
            comparisonId.isNullOrEmpty() &&
            delegationReceipts.isNullOrEmpty() &&
            status in setOf("completed", "failed", "interrupted", "paused")

    val isNormalUserChat: Boolean
        get() {
            if (!channel.isNullOrEmpty() ||
                !taskId.isNullOrEmpty() ||
                !noteId.isNullOrEmpty() ||
                !taskSourceId.isNullOrEmpty() ||
                sharedScope != null ||
                localOnly == true
            ) return false
            val raw = source?.trim().orEmpty()
            return raw.isEmpty() || raw == "user"
        }

    val latestSessionActivity: Pair<String?, Double>
        get() {
            val msgRaw = messageAt?.takeIf { it.isNotEmpty() }
            val finRaw = finishedAt?.takeIf { it.isNotEmpty() }
            val msgTs = LeverDate.timestamp(msgRaw)
            val finTs = LeverDate.timestamp(finRaw)
            if (finTs > 0.0 && finTs >= msgTs) return finRaw to finTs
            if (msgTs > 0.0) return msgRaw to msgTs
            val createdRaw = createdAt?.takeIf { it.isNotEmpty() }
            return createdRaw to LeverDate.timestamp(createdRaw)
        }

    val sessionCreatedTimestamp: Double
        get() {
            val ts = LeverDate.timestamp(createdAt)
            return if (ts > 0.0) ts else latestSessionActivity.second
        }

    val resolvedSpeed: String
        get() {
            val raw = speed.orEmpty().trim().lowercase(Locale.ROOT)
            return when {
                raw == "ultrafast" -> "ultrafast"
                raw == "fast" -> "fast"
                raw == "standard" || raw == "default" -> ""
                fast == true -> "fast"
                else -> ""
            }
        }

    val resolvedDiff: Triple<Int, Int, Int>?
        get() {
            diff?.let { d ->
                val f = d.files ?: 0
                val a = d.additions ?: 0
                val del = d.deletions ?: 0
                if (f > 0 || a > 0 || del > 0) return Triple(f, a, del)
            }
            val list = files
            if (!list.isNullOrEmpty()) {
                val a = list.sumOf { it.additions }
                val del = list.sumOf { it.deletions }
                return Triple(list.size, a, del)
            }
            return null
        }

    fun resolvedRunTiming(effectiveStatus: String? = null): RunTiming? {
        val st = effectiveStatus ?: status
        if (st == "sending" || st == "queued") return null
        val startRaw = startedAt?.takeIf { it.isNotEmpty() } ?: createdAt
        val start = LeverDate.parse(startRaw) ?: return null
        val endRaw = when {
            !finishedAt.isNullOrEmpty() -> finishedAt
            st in setOf("completed", "failed", "interrupted", "cancelled") && !updatedAt.isNullOrEmpty() -> updatedAt
            else -> null
        }
        val end = LeverDate.parse(endRaw)
        if (end != null) {
            return if (!end.isBefore(start)) RunTiming(start, end, false) else null
        }
        val ticking = st in setOf("starting", "running", "cancelling", "waiting_user")
        return if (ticking) RunTiming(start, null, true) else null
    }
}

@Immutable
data class RunTiming(
    val start: Instant,
    val end: Instant?,
    val isTicking: Boolean,
)

// MARK: - Commands, Receipts, Sync & Push

@Serializable
data class CommandIntent(
    @SerialName("private") val privateFlag: Boolean? = null,
    val id: String,
    val kind: String,
    val deviceId: String,
    val agentId: String? = null,
    val workingCopyId: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val requestId: String? = null,
    val operation: String? = null,
    val delivery: String? = null,
    val steerRunId: String? = null,
    val afterRunIds: List<String>? = null,
    val editRunId: String? = null,
    val replaceRunId: String? = null,
    val handoffFromSessionId: String? = null,
    val referenceSource: Boolean? = null,
    val allowApprovals: Boolean? = null,
    val permission: String? = null,
    val text: String? = null,
    val selection: ModelSelection? = null,
    val attachmentIds: List<String>? = null,
    val references: List<MessageReference>? = null,
    val quote: MessageQuote? = null,
    val answer: RequestAnswer? = null,
) {
    fun toPeerCommandJson(): JsonObject = when (kind) {
        "send" -> buildJsonObject {
            agentId?.let { put("agentId", it) }
            workingCopyId?.let { put("workingCopyId", it) }
            chatId?.let { put("chatId", it) }
            sessionId?.let { put("sessionId", it) }
            operation?.let { put("operation", it) }
            delivery?.let { put("delivery", it) }
            steerRunId?.let { put("steerRunId", it) }
            afterRunIds?.let { put("afterRunIds", LeverJson.encodeToJsonElement(it)) }
            editRunId?.let { put("editRunId", it) }
            replaceRunId?.let { put("replaceRunId", it) }
            handoffFromSessionId?.let { put("handoffFromSessionId", it) }
            referenceSource?.let { put("referenceSource", it) }
            text?.let { put("text", it) }
            selection?.let { put("selection", LeverJson.encodeToJsonElement(it)) }
            attachmentIds?.let { put("attachmentIds", LeverJson.encodeToJsonElement(it)) }
            references?.let { put("references", LeverJson.encodeToJsonElement(it)) }
            quote?.let { put("quote", LeverJson.encodeToJsonElement(it)) }
            put("commandId", id)
        }
        "answer" -> {
            val ans = answer?.let { LeverJson.encodeToJsonElement(it).jsonObject }
            buildJsonObject {
                ans?.forEach { (k, v) -> put(k, v) }
                put("commandId", id)
            }
        }
        "queue_action" -> buildJsonObject {
            operation?.let { put("action", it) }
            steerRunId?.let { put("steerRunId", it) }
            put("commandId", id)
        }
        "allow_run" -> buildJsonObject {
            allowApprovals?.let { put("allow", it) }
            put("commandId", id)
        }
        "set_permission" -> buildJsonObject {
            permission?.let { put("permission", it) }
            put("commandId", id)
        }
        else -> buildJsonObject { put("commandId", id) }
    }
}

@Serializable
data class CommandReceipt(
    val id: String = "",
    val status: String = "",
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val detail: String? = null,
)

@Serializable
data class InboxItem(
    val intent: CommandIntent,
    val receipt: CommandReceipt,
)

@Serializable
data class ReadMark(
    val sessionId: String,
    val sequence: Long,
)

@Serializable
data class ClearMark(
    val sessionId: String,
    val sequence: Long,
    val markRead: Boolean? = null,
)

@Serializable
data class SyncMutationPayload(
    val id: Long,
    val kind: String,
    val sessionId: String,
    val sequence: Long? = null,
    val pinnedAt: Long? = null,
    val markRead: Boolean? = null,
)

@Serializable
data class SyncMutationsRequest(
    val clientId: String? = null,
    val mutations: List<SyncMutationPayload>,
)

@Serializable
data class SyncMutationResult(
    val id: Long,
    val status: String,
    val reason: String? = null,
    val sessionId: String? = null,
)

@Serializable
data class SyncMutationsResponse(
    val lastMutationId: Long = 0L,
    val syncCursor: SyncCursor? = null,
    val results: List<SyncMutationResult> = emptyList(),
)

data class SyncOutboxMutation(
    val id: Long,
    val deviceId: String,
    val entityKey: String,
    val kind: String,
    val sessionId: String,
    val sequence: Long? = null,
    val pinnedAt: Long? = null,
    val markRead: Boolean? = null,
    val state: String = "pending",
    val attempts: Int = 0,
    val lastError: String = "",
    val createdAt: Double = 0.0,
    val updatedAt: Double = 0.0,
) {
    fun toPayload(): SyncMutationPayload = SyncMutationPayload(
        id = id,
        kind = kind,
        sessionId = sessionId,
        sequence = sequence,
        pinnedAt = pinnedAt,
        markRead = markRead,
    )
}

@Serializable
data class PinMark(
    val sessionId: String,
    val pinnedAt: Long,
)

@Serializable
data class LocalPinOverride(
    val pinnedAt: Long,
    val baseServerPinnedAt: Long,
)

enum class LiveProgressMode(val rawValue: String) {
    ALWAYS("always"),
    ATTENTION("attention"),
    OFF("off");

    val label: String
        get() = when (this) {
            ALWAYS -> L("运行时常驻", "Always")
            ATTENTION -> L("仅待处理", "Attention")
            OFF -> L("关闭", "Off")
        }

    val descriptionText: String
        get() = when (this) {
            ALWAYS -> L(
                "有任务运行时在锁屏与通知栏持续显示实时进度，出现待审批立即高亮，结束后短暂停留自动收起",
                "Shows live progress on the lock screen and notification shade while tasks run, highlights pending approvals immediately, and dismisses briefly after completion",
            )
            ATTENTION -> L(
                "平时不常驻通知栏，仅在需要审批、回答或执行异常时亮起提醒",
                "Stays hidden normally and alerts only when approval, input, or attention is needed",
            )
            OFF -> L(
                "关闭锁屏与通知栏实时进度卡片",
                "Turns off the live progress card on the lock screen and notification shade",
            )
        }

    companion object {
        fun fromRaw(raw: String?): LiveProgressMode = entries.firstOrNull { it.rawValue == raw } ?: ALWAYS
    }
}

@Immutable
@Serializable
data class FirebaseClientConfig(
    val projectId: String = "",
    val appId: String = "",
    val apiKey: String = "",
    val senderId: String = "",
) {
    val isValid: Boolean get() = projectId.isNotBlank() && appId.isNotBlank() && apiKey.isNotBlank() && senderId.isNotBlank()
}

@Immutable
@Serializable
data class PushSettings(
    val available: Boolean = false,
    val enabled: Boolean = false,
    val silenceWhenDesktopActive: Boolean? = true,
    val notifyRequests: Boolean? = true,
    val notifyAlerts: Boolean? = true,
    val notifyResults: Boolean? = true,
    val notifyFailures: Boolean? = true,
    val liveActivityMode: String? = LiveProgressMode.ALWAYS.rawValue,
    val liveActivitySilence: Boolean? = false,
    val firebase: FirebaseClientConfig? = null,
)

@Serializable
data class PushPreferencesRequest(
    val silenceWhenDesktopActive: Boolean? = null,
    val notifyRequests: Boolean? = null,
    val notifyAlerts: Boolean? = null,
    val notifyResults: Boolean? = null,
    val notifyFailures: Boolean? = null,
    val liveActivityMode: String? = null,
    val liveActivitySilence: Boolean? = null,
)

@Immutable
@Serializable
data class PushTargets(
    val cloud: Boolean = false,
    val directHostIds: List<String> = emptyList(),
) {
    val anyAvailable: Boolean get() = cloud || directHostIds.isNotEmpty()
}

@Immutable
@Serializable
data class CloudEntitlements(
    val plan: String = "",
    val status: String = "",
    val planSource: String = "",
    val monthlyRelayBytes: Long = 0,
    val relayUnmetered: Boolean = false,
    val usedBytesIn: Long = 0,
    val usedBytesOut: Long = 0,
    val maxDevices: Int = 0,
    val maxOnlineHosts: Int = 0,
    val referralProUntil: String? = null,
    val checkoutEnabled: Boolean = false,
    val maxCheckoutEnabled: Boolean = false,
    val portalEnabled: Boolean = false,
) {
    val isUnmetered: Boolean
        get() = relayUnmetered || (plan.isNotBlank() && monthlyRelayBytes <= 0L)

    val isQuotaExceeded: Boolean
        get() = !isUnmetered && monthlyRelayBytes > 0L && (usedBytesIn + usedBytesOut) >= monthlyRelayBytes
}

@Immutable
@Serializable
data class CloudReferralItem(
    val id: String = "",
    val refereeEmail: String = "",
    val status: String = "",
    val rewardDays: Int = 0,
    val rewardType: String = "",
    val creditCents: Int = 0,
    val createdAt: String = "",
    val activatedAt: String? = null,
    val rewardedAt: String? = null,
)

@Immutable
@Serializable
data class CloudReferredByInfo(
    val code: String = "",
    val referrerEmail: String = "",
    val status: String = "",
    val rewardDays: Int = 0,
    val createdAt: String = "",
    val rewardedAt: String? = null,
)

@Immutable
@Serializable
data class CloudReferralSummary(
    val code: String = "",
    val inviteUrl: String = "",
    val rewardDays: Int = 14,
    val maxYearlyRewards: Int = 12,
    val claimWindowDays: Int = 7,
    val activateWindowDays: Int = 14,
    val rewardedCount: Int = 0,
    val pendingCount: Int = 0,
    val totalRewardDays: Int = 0,
    val totalCreditCents: Int = 0,
    val yearlyRewardedCount: Int = 0,
    val remainingYearlyRewards: Int = 0,
    val canClaim: Boolean = false,
    val claimDeadline: String? = null,
    val referredBy: CloudReferredByInfo? = null,
    val items: List<CloudReferralItem> = emptyList(),
)

@Immutable
@Serializable
data class CloudReferralClaimResult(
    val ok: Boolean = false,
    val rewarded: Boolean = false,
    val referral: CloudReferralSummary? = null,
    val entitlements: CloudEntitlements? = null,
)

@Immutable
@Serializable
data class CloudDeviceView(
    val id: String = "",
    val name: String = "",
    val platform: String = "",
    val role: String = "",
    val isRoot: Boolean = false,
    val online: Boolean = false,
    val relayNodeId: String? = null,
    val relayRegion: String? = null,
    val revokedAt: String? = null,
    val verifiedEndorsed: Boolean = false,
    val current: Boolean = false,
) {
    val relayDisplayLabel: String?
        get() = relayNodeId?.trim()?.takeIf { it.isNotEmpty() }
            ?: relayRegion?.trim()?.takeIf { it.isNotEmpty() }
}

@Immutable
@Serializable
data class CloudAuthProviderInfo(
    val id: String = "",
    val name: String = "",
    val webFlow: Boolean = false,
    val nativeIos: Boolean = false,
)

@Immutable
@Serializable
data class CloudAuthProvidersResponse(
    val emailOtp: Boolean = true,
    val oauth: List<CloudAuthProviderInfo> = emptyList(),
)

@Immutable
@Serializable
data class CloudAuthIdentity(
    val provider: String = "",
    val email: String = "",
    val createdAt: String = "",
)

@Immutable
@Serializable
data class CloudOAuthStartResponse(
    val loginId: String = "",
    val provider: String = "",
    val authUrl: String = "",
    val expiresAt: String = "",
)

@Immutable
data class CloudOAuthCallbackEvent(
    val code: String? = null,
    val error: String? = null,
    val provider: String? = null,
    val intent: String? = null,
    val state: String? = null,
)

@Immutable
@Serializable
data class CloudAccountAvatar(
    val kind: String = "monogram",
    val color: String = "",
    val value: String = "",
)

@Immutable
@Serializable
data class CloudSessionInfo(
    val id: String = "",
    val deviceId: String = "",
    val deviceName: String = "",
    val devicePlatform: String = "",
    val deviceRole: String = "",
    val userAgent: String = "",
    val accessExpiresAt: String = "",
    val refreshExpiresAt: String = "",
    val ephemeral: Boolean = false,
    val maxExpiresAt: String = "",
    val createdAt: String = "",
    val current: Boolean = false,
)

@Immutable
@Serializable
data class CloudReauthStartResponse(
    val challengeId: String = "",
    val email: String = "",
    val expiresIn: Int = 0,
)

@Immutable
@Serializable
data class CloudStatusResponse(
    val enabled: Boolean = false,
    val signedIn: Boolean = false,
    val sessionExpired: Boolean = false,
    val cached: Boolean = false,
    val error: String = "",
    val controlPlaneUrl: String = "",
    val email: String = "",
    val displayName: String = "",
    val avatar: CloudAccountAvatar? = null,
    val createdAt: String = "",
    val accountId: String = "",
    val deviceId: String = "",
    val registered: Boolean = false,
    val isRoot: Boolean = false,
    val endorsed: Boolean = false,
    val freshPrimaryAuth: Boolean = false,
    val ephemeral: Boolean = false,
    val entitlements: CloudEntitlements? = null,
    val devices: List<CloudDeviceView> = emptyList(),
    val identities: List<CloudAuthIdentity> = emptyList(),
    val sessions: List<CloudSessionInfo> = emptyList(),
)

@Immutable
@Serializable
data class RelayConfigStatus(
    val enabled: Boolean = false,
    val endpoint: String = "",
    val quicPort: Int = 0,
    val tlsPin: String = "",
    val hasSecret: Boolean = false,
    val deviceId: String = "",
)

@Immutable
@Serializable
data class CloudVerifyResponse(
    val ok: Boolean = false,
    val intent: String = "",
    val provider: String = "",
    val email: String = "",
    val registered: Boolean = false,
    val isRoot: Boolean = false,
    val endorsed: Boolean = false,
)

@Immutable
@Serializable
data class CloudInviteStartResponse(
    val inviteId: String = "",
    val qrLink: String = "",
    val expiresAt: String = "",
)

@Immutable
@Serializable
data class CloudInviteDeviceInfo(
    val name: String = "",
)

@Immutable
@Serializable
data class CloudInvitePollResponse(
    val status: String = "",
    val device: CloudInviteDeviceInfo? = null,
)

@Immutable
@Serializable
data class CloudSyncResponse(
    val syncedHosts: Int = 0,
)

@Immutable
@Serializable
data class PushNotice(
    val hubId: String = "",
    val spaceId: String = "",
    val deviceId: String = "",
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val requestId: String? = null,
    val kind: String = "",
    val subKind: String? = null,
    val noticeId: String? = null,
    val requestKind: String? = null,
    val allowOptionId: String? = null,
    val denyOptionId: String? = null,
    val deviceName: String? = null,
    val agentId: String? = null,
    val agentName: String? = null,
    val sessionTitle: String? = null,
    val summary: String? = null,
)

// MARK: - Native Peer Payloads (PeerIndex / PeerHistory / Events / Usage)

@Serializable
data class SyncCursor(
    val epoch: String = "",
    val sequence: Long = 0L,
)

@Serializable
data class PeerIndex(
    val delegationSettings: DelegationSettingsSpec? = null,
    val permissionSettings: PermissionSettingsSpec? = null,
    val agents: List<Agent>? = null,
    val agentGroups: Map<String, List<DirectoryGroup>>? = null,
    val chats: List<Chat>? = null,
    val conversations: List<Session>? = null,
    val activeRuns: List<ArchiveRecord>? = null,
    val runs: List<PeerHistory.Run>? = null,
    val requests: List<PeerHistory.Request>? = null,
    val cursor: Long? = null,
    val syncCursor: SyncCursor? = null,
    val lastMutationId: Long? = null,
    val incremental: Boolean? = null,
    val noChanges: Boolean? = null,
    val reset: Boolean? = null,
    val allAgentIds: List<String>? = null,
    val allChatIds: List<String>? = null,
    val allConversationIds: List<String>? = null,
    val node: PeerNodeInfo? = null,
) {
    /** Only a full, live overview can introduce an already paired host before discovery finishes. */
    internal fun pairedDevice(id: String, fromCache: Boolean): DeviceInfo? {
        val descriptor = node ?: return null
        if (fromCache || incremental == true || descriptor.nodeId != id ||
            descriptor.minCompatibleProtocol <= 0 || !descriptor.supportsChat ||
            descriptor.accessLevel !in setOf("chat", "workspace", "admin")) return null
        return DeviceInfo(
            id = id, spaceId = id, name = descriptor.name ?: id,
            platform = descriptor.platform.orEmpty(), role = "workstation", online = true,
            draining = descriptor.draining == true, node = descriptor,
        )
    }

    @Serializable
    data class Agent(
        val id: String,
        val name: String = "",
        val createdAt: String? = null,
        val updatedAt: String? = null,
        val localOnly: Boolean? = null,
        val archived: Boolean? = null,
        val avatar: AvatarSpec? = null,
        val profile: Profile = Profile(),
    ) {
        @Serializable
        data class Profile(
            val projectId: String? = null,
            val description: String? = null,
            val instructions: String? = null,
            val provider: String? = null,
            val model: String? = null,
            val effort: String? = null,
            val speed: String? = null,
            val permission: String? = null,
            val fast: Boolean? = null,
            val roots: List<WorkspaceRoot>? = null,
            val primaryRootId: String? = null,
            val skills: List<String>? = null,
            val disabledSkills: List<String>? = null,
            val delegationPolicy: String? = null,
            val delegations: List<DelegationRuleSpec>? = null,
            val acceptDelegations: Boolean? = null,
            val allowRemoteDelegation: Boolean? = null,
            val maxDelegationDepth: Int? = null,
            val memoryEnabled: Boolean? = null,
            val memoryIsolateExternal: Boolean? = null,
            val disableNativeMemory: Boolean? = null,
            val backgroundTopicModel: ModelTargetSpec? = null,
            val subagentModel: ModelTargetSpec? = null,
            val delegationWaitMode: String? = null,
        )

        fun toRecord(): ArchiveRecord = ArchiveRecord(
            kind = "agent",
            id = id,
            title = name,
            createdAt = createdAt,
            updatedAt = updatedAt,
            localOnly = localOnly,
            archived = archived,
            avatarSpec = avatar,
            projectId = profile.projectId,
            description = profile.description,
            instructions = profile.instructions,
            provider = profile.provider,
            model = profile.model,
            effort = profile.effort,
            fast = profile.fast,
            speed = profile.speed,
            permission = profile.permission,
            workspaceRoots = profile.roots,
            primaryRootId = profile.primaryRootId,
            skills = profile.skills,
            disabledSkills = profile.disabledSkills,
            delegationPolicy = profile.delegationPolicy,
            delegations = profile.delegations,
            acceptDelegations = profile.acceptDelegations,
            allowRemoteDelegation = profile.allowRemoteDelegation,
            maxDelegationDepth = profile.maxDelegationDepth,
            memoryEnabled = profile.memoryEnabled,
            memoryIsolateExternal = profile.memoryIsolateExternal,
            disableNativeMemory = profile.disableNativeMemory,
            backgroundTopicModel = profile.backgroundTopicModel,
            subagentModel = profile.subagentModel,
            delegationWaitMode = profile.delegationWaitMode,
        )
    }

    @Serializable
    data class Chat(
        val id: String,
        val agentId: String = "",
        val title: String = "",
        val source: String? = null,
        val channel: String? = null,
        val taskId: String? = null,
        val noteId: String? = null,
        val taskSourceId: String? = null,
        val localOnly: Boolean? = null,
        val sharedScope: SharedScopeSpec? = null,
        val delegationSender: DelegationSenderSpec? = null,
        val createdAt: String? = null,
        val updatedAt: String? = null,
    ) {
        fun toRecord(): ArchiveRecord = ArchiveRecord(
            kind = "chat",
            id = id,
            agentId = agentId,
            title = title,
            source = source,
            channel = channel,
            taskId = taskId,
            noteId = noteId,
            taskSourceId = taskSourceId,
            localOnly = localOnly,
            sharedScope = sharedScope,
            delegationSender = delegationSender,
            createdAt = createdAt,
            updatedAt = updatedAt,
        )
    }

    @Serializable
    data class ChannelOrigin(
        val channel: String? = null,
        val botId: String? = null,
        val botName: String? = null,
    )

    @Serializable
    data class Session(
        val id: String,
        val chatId: String = "",
        val agentId: String = "",
        val kind: String = "main",
        val source: String? = null,
        val taskId: String? = null,
        val automationId: String? = null,
        val channel: ChannelOrigin? = null,
        val delegationSender: DelegationSenderSpec? = null,
        val title: String? = null,
        val preview: String? = null,
        val messageAt: String? = null,
        val finishedAt: String? = null,
        val sourceRunId: String? = null,
        val parentRunId: String? = null,
        val workingCopyId: String? = null,
        val workingCopyName: String? = null,
        val unreadSequence: Long? = null,
        val readSequence: Long? = null,
        val readAt: Long? = null,
        val manualUnreadSequence: Long? = null,
        val clearedSequence: Long? = null,
        val pinnedAt: Long? = null,
        val protectedAttention: Boolean? = null,
        val syncSeq: Long? = null,
        val queuePaused: Boolean? = null,
        val backgroundOnly: Boolean? = null,
        val createdAt: String? = null,
        val selection: ModelSelection? = null,
        val comparison: ComparisonOrigin? = null,
        val opening: TopicOpening? = null,
        val handoffFrom: SessionHandoff? = null,
        val evidences: List<SessionEvidence>? = null,
        val contextResets: List<ContextReset>? = null,
    ) {
        fun toRecord(): ArchiveRecord = ArchiveRecord(
            kind = "session",
            id = id,
            agentId = agentId,
            chatId = chatId,
            title = title,
            type = kind,
            source = source,
            taskId = taskId,
            automationId = automationId,
            channel = channel?.channel,
            delegationSender = delegationSender,
            preview = preview,
            messageAt = messageAt,
            finishedAt = finishedAt,
            sourceRunId = sourceRunId,
            parentRunId = parentRunId,
            backgroundOnly = backgroundOnly,
            workingCopyId = workingCopyId,
            workingCopyName = workingCopyName,
            unreadSequence = unreadSequence,
            readSequence = readSequence,
            readAt = readAt,
            manualUnreadSequence = manualUnreadSequence,
            clearedSequence = clearedSequence,
            pinnedAt = pinnedAt,
            protectedAttention = protectedAttention,
            syncSeq = syncSeq,
            queuePaused = queuePaused,
            createdAt = createdAt,
            comparison = comparison,
            opening = opening,
            handoffFrom = handoffFrom,
            evidences = evidences,
            contextResets = contextResets,
            provider = selection?.provider,
            model = selection?.model,
            effort = selection?.effort,
            fast = selection?.fast,
            speed = selection?.speed,
            permission = selection?.permission,
        )
    }

    fun activeSessionStatusById(): Map<String, Pair<String, Int>> {
        val visibility = delegationSettings?.effectiveVisibility ?: "silent"
        val showRunningDelegations = visibility == "running" || visibility == "always"
        val runMetaById = runs.orEmpty().associate { it.id to ((it.quiet == true) to (it.localDelegation == true)) }
        val activeBySession = mutableMapOf<String, Pair<String, Int>>()
        for (run in activeRuns.orEmpty()) {
            if (run.superseded == true) continue
            val sid = run.sessionId?.takeIf { it.isNotEmpty() } ?: continue
            val st = run.status.orEmpty()
            val pending = run.pendingCount ?: 0
            val meta = runMetaById[run.id]
            val isQuiet = run.quiet == true || meta?.first == true
            val isLocalDel = run.localDelegation == true || meta?.second == true
            if (isQuiet && st != "waiting_user" && st != "unknown" && pending == 0 &&
                !(showRunningDelegations && isLocalDel && isActiveRunStatus(st))
            ) continue
            val prev = activeBySession[sid]
            val best = if (prev != null && runStatusPriority(prev.first) > runStatusPriority(st)) prev.first else st
            activeBySession[sid] = best to ((prev?.second ?: 0) + pending)
        }
        val pendingRequestsBySession = mutableMapOf<String, Int>()
        for (req in requests.orEmpty()) {
            if (req.status == "pending" && req.sessionId.isNotEmpty()) {
                pendingRequestsBySession[req.sessionId] = (pendingRequestsBySession[req.sessionId] ?: 0) + 1
            }
        }
        for ((sid, reqPending) in pendingRequestsBySession) {
            val prev = activeBySession[sid]
            val best = if (prev != null && runStatusPriority(prev.first) > runStatusPriority("waiting_user")) {
                prev.first
            } else {
                "waiting_user"
            }
            activeBySession[sid] = best to maxOf(prev?.second ?: 0, reqPending)
        }
        return activeBySession
    }

    fun toRecords(): List<ArchiveRecord> {
        val activeBySession = activeSessionStatusById()
        val sessions = conversations.orEmpty().map { sess ->
            val base = sess.toRecord()
            val active = activeBySession[sess.id]
            if (active != null) {
                val alreadyCleared = (sess.clearedSequence ?: 0L) > 0L && (sess.clearedSequence ?: 0L) >= (sess.unreadSequence ?: 0L)
                base.copy(
                    activeStatus = if (!(alreadyCleared && active.first == "paused") && active.first.isNotEmpty()) active.first else base.activeStatus,
                    pendingCount = if (active.second > 0) active.second else base.pendingCount,
                )
            } else base
        }
        val agentRecords = agents.orEmpty().map { agent ->
            val rec = agent.toRecord()
            rec.copy(groups = agentGroups?.get(agent.id))
        }
        return agentRecords + chats.orEmpty().map { it.toRecord() } + sessions
    }
}

@Serializable
data class ChatDelegationsSpec(
    val outgoing: Map<String, List<DelegationTargetSpec>>? = null,
)

@Serializable
data class ChatTimelineEntry(
    val sequence: Long? = null,
    val kind: String? = null,
    val comparisonId: String? = null,
)

@Serializable
data class PeerHistory(
    val delegations: ChatDelegationsSpec? = null,
    val chat: PeerIndex.Chat? = null,
    val session: PeerIndex.Session? = null,
    val sessions: List<PeerIndex.Session>? = null,
    val entries: List<ChatTimelineEntry>? = null,
    val runs: List<Run>? = null,
    val queuedRuns: List<Run>? = null,
    val requests: List<Request>? = null,
    val comparisons: List<ComparisonRecord>? = null,
    val hasMore: Boolean? = null,
    val nextBefore: Long? = null,
    val cursor: Long? = null,
    val syncCursor: SyncCursor? = null,
    val windowRunIds: List<String>? = null,
    val windowMinSequence: Long? = null,
) {
    val minEntrySequence: Long?
        get() = entries.orEmpty().mapNotNull { it.sequence }.filter { it > 0L }.minOrNull()
    @Serializable
    data class Run(
        val id: String,
        val commandId: String? = null,
        val sessionId: String = "",
        val chatId: String = "",
        val input: String = "",
        val status: String = "",
        val agentId: String? = null,
        val error: String? = null,
        val createdAt: String? = null,
        val startedAt: String? = null,
        val updatedAt: String? = null,
        val finishedAt: String? = null,
        val superseded: Boolean? = null,
        val continued: Boolean? = null,
        val canSteer: Boolean? = null,
        val steerPending: Boolean? = null,
        val modelQueuePosition: Int? = null,
        val canPause: Boolean? = null,
        val pauseRequested: Boolean? = null,
        val canFinishWaiting: Boolean? = null,
        val backgroundTasks: List<RunBackgroundTask>? = null,
        val backgroundOutcome: String? = null,
        val allowApprovals: Boolean? = null,
        val permissionMutable: Boolean? = null,
        val quiet: Boolean? = null,
        val localDelegation: Boolean? = null,
        val operation: String? = null,
        val delivery: String? = null,
        val steerRunId: String? = null,
        val comparisonId: String? = null,
        val afterRunIds: List<String>? = null,
        val waitingOn: List<RunDependency>? = null,
        val scopePaths: List<String>? = null,
        val sequence: Long? = null,
        val unreadSequence: Long? = null,
        val attachments: List<AttachmentRef>? = null,
        val references: List<MessageReference>? = null,
        val items: List<RunItem>? = null,
        val stepCount: Int? = null,
        val files: List<FileStat>? = null,
        val diff: DiffSummary? = null,
        val selection: ModelSelection? = null,
        val createdAgents: List<CreatedAgentRef>? = null,
        val createdTopics: List<CreatedTopicRef>? = null,
        val notifications: List<PeerScriptNotification>? = null,
        val delegationReceipts: List<DelegationReceiptSpec>? = null,
        val quote: MessageQuote? = null,
        val autoRetryAt: String? = null,
        val autoRetryCount: Int? = null,
        val autoRetryReason: String? = null,
        val channel: ChannelTurnSpec? = null,
    ) {
        fun toRecord(delegations: ChatDelegationsSpec? = null): ArchiveRecord = ArchiveRecord(
            kind = "run",
            subagentRuns = delegations?.outgoing?.get(id)?.filter { it.subagent && it.sessionId.isNotBlank() },
            id = id,
            agentId = agentId,
            chatId = chatId,
            sessionId = sessionId,
            status = status,
            superseded = superseded,
            continued = continued,
            canSteer = canSteer,
            steerPending = steerPending,
            modelQueuePosition = modelQueuePosition,
            canPause = canPause,
            pauseRequested = pauseRequested,
            canFinishWaiting = canFinishWaiting,
            backgroundTasks = backgroundTasks,
            backgroundOutcome = backgroundOutcome,
            allowApprovals = allowApprovals,
            permissionMutable = permissionMutable,
            quiet = quiet,
            localDelegation = localDelegation,
            operation = operation,
            delivery = delivery,
            steerRunId = steerRunId,
            comparisonId = comparisonId,
            afterRunIds = afterRunIds,
            waitingOn = waitingOn,
            scopePaths = scopePaths,
            text = input,
            items = items,
            stepCount = stepCount,
            files = files,
            diff = diff,
            sequence = sequence,
            unreadSequence = unreadSequence,
            attachments = attachments,
            references = references,
            createdAgents = createdAgents,
            createdTopics = createdTopics,
            notifications = notifications,
            delegationReceipts = delegationReceipts,
            quote = quote,
            autoRetryAt = autoRetryAt,
            autoRetryCount = autoRetryCount,
            autoRetryReason = autoRetryReason,
            channelTurn = channel,
            error = error,
            createdAt = createdAt,
            startedAt = startedAt,
            updatedAt = updatedAt,
            finishedAt = finishedAt,
            provider = selection?.provider,
            model = selection?.model,
            effort = selection?.effort,
            fast = selection?.fast,
            speed = selection?.speed,
            permission = selection?.permission,
        )
    }

    @Serializable
    data class Request(
        val id: String,
        val sessionId: String = "",
        val chatId: String = "",
        val runId: String = "",
        val kind: String = "",
        val status: String = "",
        val title: String = "",
        val detail: String? = null,
        val delegationAgentId: String? = null,
        val subagentId: String? = null,
        val answeredByUserId: String? = null,
        val options: List<RequestOption>? = null,
        val questions: List<RequestQuestion>? = null,
        val answer: RequestAnswer? = null,
        val allowOnce: RequestAnswer? = null,
        val expiresAt: String? = null,
        val autoAnswered: Boolean? = null,
        val clarifications: List<RequestClarification>? = null,
        val createdAt: String? = null,
        val updatedAt: String? = null,
    ) {
        fun toRecord(): ArchiveRecord = ArchiveRecord(
            kind = "request",
            id = id,
            chatId = chatId,
            sessionId = sessionId,
            runId = runId,
            title = title,
            status = status,
            type = kind,
            text = detail,
            questions = questions,
            options = options,
            answer = answer,
            allowOnce = allowOnce,
            delegationAgentId = delegationAgentId,
            subagentId = subagentId,
            answeredByUserId = answeredByUserId,
            expiresAt = expiresAt,
            autoAnswered = autoAnswered,
            clarifications = clarifications,
            createdAt = createdAt,
            updatedAt = updatedAt,
        )
    }

    fun toRecords(): List<ArchiveRecord> = buildList {
        chat?.let { add(it.toRecord()) }
        session?.let { add(it.toRecord()) }
        sessions.orEmpty().forEach { add(it.toRecord()) }
        runs.orEmpty().forEach { add(it.toRecord(delegations)) }
        requests.orEmpty().forEach { add(it.toRecord()) }
    }

    fun toQueuedRecords(): List<ArchiveRecord> = queuedRuns.orEmpty().map { it.toRecord() }
}

@Immutable
@Serializable
data class PeerNotificationAction(
    val id: String = "",
    val label: String = "",
    val reply: String? = null,
    val style: String? = null,
)

@Immutable
@Serializable
data class PeerNotificationPayload(
    val label: String? = null,
    val text: String = "",
    val editable: Boolean? = null,
) {
    val isEditable: Boolean get() = editable != false
}

@Immutable
@Serializable
data class PeerNotificationActionReceipt(
    val actionId: String = "",
    val label: String = "",
    val editedText: String? = null,
    val note: String? = null,
    val runId: String = "",
    val commandId: String? = null,
    val actedAt: String = "",
    val muted: Boolean? = null,
)

@Immutable
@Serializable
data class PeerScriptNotification(
    val id: String = "",
    val title: String = "",
    val body: String? = null,
    val severity: String? = null,
    val createdAt: String? = null,
    val badge: String? = null,
    val meta: List<String>? = null,
    val payload: PeerNotificationPayload? = null,
    val actions: List<PeerNotificationAction>? = null,
    val acted: PeerNotificationActionReceipt? = null,
    val inline: Boolean = false,
)

@Serializable
data class NotificationActItemBody(
    val noticeId: String,
    val actionId: String? = null,
    val editedText: String? = null,
    val note: String? = null,
)

@Serializable
data class NotificationActBody(
    val commandId: String,
    val items: List<NotificationActItemBody>,
    val note: String? = null,
)

@Serializable
data class NotificationActResponse(
    val run: PeerHistory.Run,
    val sourceRun: PeerHistory.Run,
    val dismissed: Boolean = false,
)

@Serializable
data class PeerSignalEvent(
    val type: String? = null,
    val epoch: String? = null,
    val nodeId: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val runStatus: String? = null,
    val runWaiting: Boolean? = null,
    val runModelQueuePosition: Int? = null,
    val runCanPause: Boolean? = null,
    val requestId: String? = null,
    val taskNoteId: String? = null,
    val taskNoteVersion: String? = null,
    val readSequence: Long? = null,
    val readAt: Long? = null,
    val manualUnreadSequence: Long? = null,
    val readAheadChanged: Boolean? = null,
    val clearedSequence: Long? = null,
    val sequence: Long? = null,
    val scriptNotification: PeerScriptNotification? = null,
)

@Serializable
data class PeerTextProgress(
    val id: String = "",
    val kind: String = "",
    val rev: Long? = null,
    val text: String? = null,
    val offset: Int? = null,
    val delta: String? = null,
    val base: String? = null,
    val append: String? = null,
)

@Serializable
data class PeerLiveProgressEvent(
    val type: String? = null,
    val epoch: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val progress: PeerTextProgress? = null,
)

@Serializable
data class PeerLiveProgressEnvelope(
    val nodeId: String = "",
    val chatId: String = "",
    val event: PeerLiveProgressEvent = PeerLiveProgressEvent(),
)

@Serializable
data class PeerChatStreamEvent(
    val type: String? = null,
    val epoch: String? = null,
    val chatId: String? = null,
    val sessionId: String? = null,
    val runId: String? = null,
    val requestId: String? = null,
    val readSequence: Long? = null,
    val readAt: Long? = null,
    val manualUnreadSequence: Long? = null,
    val readAheadChanged: Boolean? = null,
    val clearedSequence: Long? = null,
    val sequence: Long? = null,
    val run: PeerHistory.Run? = null,
    val request: PeerHistory.Request? = null,
    val conversation: PeerIndex.Session? = null,
    val scriptNotification: PeerScriptNotification? = null,
)

@Serializable
data class PeerChatStreamEnvelope(
    val nodeId: String = "",
    val chatId: String = "",
    val event: PeerChatStreamEvent = PeerChatStreamEvent(),
)

// MARK: - Usage Overview

@Immutable
@Serializable
data class UsageWindow(
    val id: String,
    val group: String? = null,
    val minutes: Int? = null,
    val usedPercent: Double = 0.0,
    val resetsAt: String? = null,
) {
    fun isLive(now: Instant = Instant.now()): Boolean {
        val reset = LeverDate.parse(resetsAt) ?: return true
        return reset.isAfter(now)
    }
}

@Immutable
@Serializable
data class PeerProviderUsage(
    val providerId: String,
    val providerIds: List<String>? = null,
    val name: String = "",
    val type: String = "",
    val pluginId: String? = null,
    val accountKey: String? = null,
    val accountLabel: String? = null,
    val plan: String? = null,
    val windows: List<UsageWindow> = emptyList(),
    val sampledAt: String? = null,
    val stale: Boolean? = null,
    val notice: String? = null,
)

@Immutable
@Serializable
data class LocalUsageQuickPeriod(
    val tokens: Long = 0L,
    val costUsd: Double = 0.0,
    val cacheHitRate: Double = 0.0,
    val sessions: Int = 0,
    val runs: Int = 0,
)

@Immutable
@Serializable
data class LocalUsageQuickSummary(
    val today: LocalUsageQuickPeriod = LocalUsageQuickPeriod(),
    val last7d: LocalUsageQuickPeriod = LocalUsageQuickPeriod(),
    val readAt: String? = null,
)

@Immutable
@Serializable
data class DeviceUsageOverview(
    val subscriptions: List<PeerProviderUsage> = emptyList(),
    val local: LocalUsageQuickSummary? = null,
    val fetchedAt: String? = null,
)

// MARK: - Preferences & UI Navigation / Projections

enum class AppThemePreference(val rawValue: String) {
    SYSTEM("system"),
    LIGHT("light"),
    DARK("dark");

    val label: String
        get() = when (this) {
            SYSTEM -> L("跟随系统", "System")
            LIGHT -> L("浅色", "Light")
            DARK -> L("深色", "Dark")
        }

    companion object {
        fun fromRaw(raw: String?): AppThemePreference = entries.firstOrNull { it.rawValue == raw } ?: SYSTEM
    }
}

enum class AgentSortPreference(val rawValue: String) {
    RECENT("recent"),
    NAME("name"),
    MANUAL("manual");

    val label: String
        get() = when (this) {
            RECENT -> L("最近活跃", "Recent")
            NAME -> L("按名称", "Name")
            MANUAL -> L("手动排序", "Manual")
        }

    val descriptionText: String
        get() = when (this) {
            RECENT -> L(
                "按最新消息、回复及工作任务完成时间自动排序；置顶对话保持在顶部。",
                "Sorts automatically by latest messages, replies, and completed tasks; pinned chats stay on top.",
            )
            NAME -> L(
                "按 Agent 名称顺序排列；置顶对话保持在顶部。",
                "Sorts alphabetically by agent name; pinned chats stay on top.",
            )
            MANUAL -> L(
                "按你设定的顺序固定排列，不会因新消息或工作任务完成而变化。",
                "Keeps your custom order fixed without shifting on new messages or completed tasks.",
            )
        }

    companion object {
        fun fromRaw(raw: String?): AgentSortPreference = entries.firstOrNull { it.rawValue == raw } ?: RECENT
    }
}

enum class TopicSortPreference(val rawValue: String) {
    CREATED_ASC("created-asc"),
    CREATED_DESC("created-desc"),
    RECENT("recent");

    val label: String
        get() = when (this) {
            CREATED_ASC -> L("按创建顺序", "Oldest")
            CREATED_DESC -> L("最新创建在前", "Newest")
            RECENT -> L("最近活跃上移", "Recent")
        }

    val descriptionText: String
        get() = when (this) {
            CREATED_ASC -> L(
                "默认按创建时间从上往下排列，与对话内话题生长方向一致；置顶话题保持在顶部。",
                "Orders topics from oldest to newest to match the chat flow; pinned topics stay on top.",
            )
            CREATED_DESC -> L(
                "按创建时间将最新话题排在顶部；置顶话题保持在顶部。",
                "Places newly created topics at the top; pinned topics stay on top.",
            )
            RECENT -> L(
                "话题有新消息或动态时自动移至顶部；置顶话题保持在顶部。",
                "Moves topics to the top whenever new messages or activity arrive; pinned topics stay on top.",
            )
        }

    companion object {
        fun fromRaw(raw: String?): TopicSortPreference = entries.firstOrNull { it.rawValue == raw } ?: CREATED_ASC
    }
}

enum class MainTab {
    CHATS,
    WORKS,
    AUTOMATIONS,
    SETTINGS;

    val label: String
        get() = when (this) {
            CHATS -> L("对话", "Chats")
            WORKS -> L("工作", "Works")
            AUTOMATIONS -> L("自动化", "Automations")
            SETTINGS -> L("我", "Me")
        }
}

enum class ChatViewScope {
    SINGLE_CHAT,
}

@Immutable
data class ChatRoute(
    val deviceId: String,
    val agentId: String,
    val chatId: String? = null,
    val isPrivate: Boolean = false,
    val initialTopicId: String? = null,
    val scope: ChatViewScope = ChatViewScope.SINGLE_CHAT,
    val startWithNewTopic: Boolean = false,
) {
    val id: String get() = "$deviceId:$agentId:${scope.name}:${chatId ?: "new"}:$isPrivate"
}

@Immutable
data class TopicRoute(
    val deviceId: String,
    val agentId: String,
    val chatId: String,
    val isPrivate: Boolean = false,
    val topicId: String,
)

@Immutable
data class ActiveTopicCue(
    val id: String,
    val chatId: String,
    val isPrivate: Boolean,
    val title: String,
    val status: String, // "approval" | "running" | "unread" | "idle"
    val pendingCount: Int,
    val isUnread: Boolean,
    val unreadSequence: Long,
    val canClear: Boolean,
    val replyCount: Int,
    val preview: String,
    val updatedText: String,
    val isPinned: Boolean = false,
    val pinnedAt: Long = 0L,
    val draftPreview: String? = null,
    val draftKey: String? = null,
) {
    val hasDraft: Boolean get() = draftKey != null
}

@Immutable
data class AgentFeedRow(
    val id: String,
    val device: DeviceInfo,
    val agentId: String,
    val name: String,
    val avatar: String? = null,
    val avatarSpec: AvatarSpec? = null,
    val model: String? = null,
    val provider: String? = null,
    val models: List<ModelOption> = emptyList(),
    val latestChat: ArchiveRecord? = null,
    val chatCount: Int = 0,
    val unreadSessionCount: Int = 0,
    val pendingApprovalCount: Int = 0,
    val isRunning: Boolean = false,
    val sortTimestamp: Double = 0.0,
    val createdTimestamp: Double = 0.0,
    val timeText: String = "",
    val preview: String = "",
    val cleanPreview: String = "",
    val isPrivate: Boolean = false,
    val activeTopics: List<ActiveTopicCue> = emptyList(),
    val unreadSessionMarks: List<ReadMark> = emptyList(),
    val clearableMarks: List<ClearMark> = emptyList(),
    val clearableReadMarks: List<ReadMark> = emptyList(),
    val clearableCount: Int = 0,
    val pinnedTopicCount: Int = 0,
    val chatDraftPreview: String? = null,
    val chatDraftKey: String? = null,
    val topicDraftPreview: String? = null,
    val draftCount: Int = 0,
)

@Immutable
data class AgentDrawerTopicItem(
    val id: String,
    val chatId: String,
    val chatTitle: String,
    val isPrivate: Boolean,
    val title: String,
    val preview: String,
    val status: String,
    val isUnread: Boolean,
    val isCleared: Boolean,
    val canClear: Boolean,
    val unreadSequence: Long,
    val replyCount: Int,
    val createdTimestamp: Double = 0.0,
    val sortTimestamp: Double = 0.0,
    val timeText: String = "",
    val isPinned: Boolean = false,
    val pinnedAt: Long = 0L,
    val draftPreview: String? = null,
    val draftKey: String? = null,
    val sourceBadge: String? = null,
)

@Immutable
data class AgentDrawerChatItem(
    val id: String,
    val isPrivate: Boolean,
    val title: String,
    val preview: String,
    val topicCount: Int,
    val activeTopicCount: Int,
    val hasMainUnread: Boolean,
    val mainIsRunning: Boolean,
    val mainPendingCount: Int,
    val isHistory: Boolean,
    val clearMarks: List<ClearMark> = emptyList(),
    val clearReadMarks: List<ReadMark> = emptyList(),
    val sortTimestamp: Double = 0.0,
    val timeText: String = "",
    val draftPreview: String? = null,
    val draftKey: String? = null,
    val sourceBadge: String? = null,
)

@Immutable
data class AgentDrawerData(
    val canonicalMainChat: AgentDrawerChatItem? = null,
    val activeTopics: List<AgentDrawerTopicItem> = emptyList(),
    val activeChats: List<AgentDrawerChatItem> = emptyList(),
    val clearedTopics: List<AgentDrawerTopicItem> = emptyList(),
    val historyChats: List<AgentDrawerChatItem> = emptyList(),
    val legacyChats: List<AgentDrawerChatItem> = emptyList(),
    val clearableMarks: List<ClearMark> = emptyList(),
    val clearableReadMarks: List<ReadMark> = emptyList(),
    val hasActiveSessions: Boolean = false,
)

@Serializable
data class RemoteMessageMatch(
    val nodeId: String = "",
    val nodeName: String = "",
    val agentId: String = "",
    val chatId: String = "",
    val topicId: String? = null,
    val runId: String = "",
    val createdAt: String = "",
    val text: String = "",
)

@Immutable
data class GlobalSearchHit(
    val id: String,
    val kind: Kind,
    val deviceId: String,
    val deviceName: String = "",
    val agentId: String,
    val agentName: String,
    val avatar: String? = null,
    val avatarSpec: AvatarSpec? = null,
    val chatId: String? = null,
    val topicId: String? = null,
    val isPrivate: Boolean = false,
    val title: String,
    val subtitle: String,
    val timeText: String = "",
) {
    enum class Kind {
        AGENT,
        CHAT,
        MESSAGE,
        TOPIC;

        val label: String
            get() = when (this) {
                AGENT -> L("Agent", "Agent")
                CHAT -> L("对话", "Chat")
                MESSAGE -> L("消息", "Message")
                TOPIC -> L("话题", "Topic")
            }
    }
}

@Immutable
data class TopicPreviewLine(
    val id: String,
    val isUser: Boolean,
    val text: String,
)

@Immutable
data class TopicSummary(
    val id: String,
    val chatId: String,
    val title: String,
    val rootPrompt: String,
    val latestReplyText: String,
    val latestReplyIsUser: Boolean,
    val previewLines: List<TopicPreviewLine> = emptyList(),
    val pendingRequest: ArchiveRecord? = null,
    val status: String = "done",
    val model: String? = null,
    val effort: String? = null,
    val fast: Boolean = false,
    val speed: String = "",
    val provider: String? = null,
    val permission: String? = null,
    val replyCount: Int = 0,
    val unreadSequence: Long = 0L,
    val isUnread: Boolean = false,
    val isCleared: Boolean = false,
    val canClear: Boolean = false,
    val isPinned: Boolean = false,
    val pinnedAt: Long = 0L,
    val anchorTimestamp: Double = 0.0,
    val updatedTimestamp: Double = 0.0,
    val runs: List<ArchiveRecord> = emptyList(),
    val requestsByRun: Map<String, List<ArchiveRecord>> = emptyMap(),
    val oldestRunSequence: Long? = null,
    val queuedRuns: List<ArchiveRecord> = emptyList(),
    val queuePaused: Boolean = false,
    val activeRun: ArchiveRecord? = null,
    val resumableRun: ArchiveRecord? = null,
    val draftPreview: String? = null,
    val draftKey: String? = null,
    val opening: TopicOpening? = null,
    val handoffFrom: SessionHandoff? = null,
    val evidences: List<SessionEvidence> = emptyList(),
    val isMainSession: Boolean = false,
    val isQuiet: Boolean = false,
)

@Immutable
sealed interface TimelineEntry {
    val id: String
    val sortDate: Double
    val sortSequence: Long?

    @Immutable
    data class MainRun(
        val run: ArchiveRecord,
        val requests: List<ArchiveRecord> = emptyList(),
        val backgroundTopics: List<TopicSummary> = emptyList(),
    ) : TimelineEntry {
        override val id: String get() = "run:${run.sendKey}"
        override val sortDate: Double get() = LeverDate.timestamp(run.createdAt)
        override val sortSequence: Long? get() = run.sequence
    }

    @Immutable
    data class TopicCard(val topic: TopicSummary) : TimelineEntry {
        override val id: String get() = "topic:${topic.id}"
        override val sortDate: Double get() = topic.anchorTimestamp
        override val sortSequence: Long? get() = topic.oldestRunSequence
    }

    @Immutable
    data class ComparisonCard(val comparison: ComparisonRecord) : TimelineEntry {
        override val id: String get() = "comparison:${comparison.id}"
        override val sortDate: Double get() = LeverDate.timestamp(comparison.message.createdAt)
        override val sortSequence: Long? get() = comparison.sequence
    }

    @Immutable
    data class ContextResetDivider(
        val reset: ContextReset,
        val isTrailing: Boolean = false,
    ) : TimelineEntry {
        override val id: String get() = "context-reset:${reset.id}"
        override val sortDate: Double get() = LeverDate.timestamp(reset.createdAt)
        override val sortSequence: Long? get() = reset.afterSequence
    }
}

@Immutable
data class TimelineSnapshot(
    val entries: List<TimelineEntry> = emptyList(),
    val topics: List<TopicSummary> = emptyList(),
    val mainSession: ArchiveRecord? = null,
    val mainHasQueuedRuns: Boolean = false,
    val mainQueuedRuns: List<ArchiveRecord> = emptyList(),
    val mainActiveRun: ArchiveRecord? = null,
    val mainResumableRun: ArchiveRecord? = null,
    val comparisons: List<ComparisonRecord> = emptyList(),
    val mainProvider: String? = null,
    val mainModel: String? = null,
    val mainEffort: String? = null,
    val mainFast: Boolean = false,
    val mainSpeed: String = "",
    val mainPermission: String? = null,
    val oldestMainSequence: Long? = null,
    val mainSessionSummary: TopicSummary? = null,
)

sealed interface SendTargetMode {
    data object Main : SendTargetMode
    data object NewTopic : SendTargetMode
    data class TopicReply(val topicId: String) : SendTargetMode
}

@Immutable
data class PendingSend(
    val localId: String,
    val deviceId: String,
    val agentId: String,
    val chatId: String?,
    val isPrivate: Boolean,
    val mode: SendTargetMode,
    val text: String,
    val attachments: List<AttachmentRef> = emptyList(),
    val selection: ModelSelection? = null,
    val delivery: String? = null,
    val steerRunId: String? = null,
    val createdAt: Double = System.currentTimeMillis() / 1000.0,
    val createdAtISO: String = LeverDate.isoNow(),
    val confirmedChatId: String? = null,
    val confirmedSessionId: String? = null,
    val confirmedRunId: String? = null,
    val confirmedAtMs: Long? = null,
    val excludedRunIds: Set<String> = emptySet(),
    val excludedSessionIds: Set<String> = emptySet(),
) {
    val effectiveChatId: String? get() = confirmedChatId?.takeIf { it.isNotEmpty() } ?: chatId?.takeIf { it.isNotEmpty() }
    val promptSummary: String
        get() {
            val trimmed = text.trim()
            if (trimmed.isNotEmpty()) return trimmed
            val first = attachments.firstOrNull()
            return when {
                first == null -> L("新话题", "New topic")
                attachments.size == 1 -> first.name
                else -> L("${first.name} 等 ${attachments.size} 个附件", "${first.name} (${attachments.size} attachments)")
            }
        }
}

// MARK: - Sorting & Helpers

object AgentFeedSorting {
    fun sortFeedRows(
        rows: List<AgentFeedRow>,
        preference: AgentSortPreference,
        prioritizePendingApprovals: Boolean,
        pinnedIds: Set<String>,
        manualOrder: List<String>,
    ): List<AgentFeedRow> = when (preference) {
        AgentSortPreference.MANUAL -> {
            val positions = mutableMapOf<String, Int>()
            manualOrder.forEachIndexed { idx, id -> positions.putIfAbsent(id, idx) }
            val fallback = manualOrder.size
            rows.sortedWith(
                compareBy<AgentFeedRow> { positions[it.id] ?: fallback }
                    .thenBy { it.createdTimestamp }
                    .thenBy { it.name.lowercase(Locale.ROOT) }
                    .thenBy { it.id },
            )
        }
        AgentSortPreference.NAME -> rows.sortedWith(
            Comparator { a, b ->
                val aPin = a.id in pinnedIds
                val bPin = b.id in pinnedIds
                if (aPin != bPin) return@Comparator if (aPin) -1 else 1
                if (prioritizePendingApprovals && a.pendingApprovalCount != b.pendingApprovalCount) {
                    return@Comparator b.pendingApprovalCount.compareTo(a.pendingApprovalCount)
                }
                val nameCmp = a.name.compareTo(b.name, ignoreCase = true)
                if (nameCmp != 0) return@Comparator nameCmp
                val devCmp = a.device.name.compareTo(b.device.name, ignoreCase = true)
                if (devCmp != 0) return@Comparator devCmp
                a.id.compareTo(b.id)
            },
        )
        AgentSortPreference.RECENT -> rows.sortedWith(
            Comparator { a, b ->
                val aPin = a.id in pinnedIds
                val bPin = b.id in pinnedIds
                if (aPin != bPin) return@Comparator if (aPin) -1 else 1
                if (prioritizePendingApprovals && a.pendingApprovalCount != b.pendingApprovalCount) {
                    return@Comparator b.pendingApprovalCount.compareTo(a.pendingApprovalCount)
                }
                if (a.sortTimestamp != b.sortTimestamp) return@Comparator b.sortTimestamp.compareTo(a.sortTimestamp)
                if (a.unreadSessionCount != b.unreadSessionCount) return@Comparator b.unreadSessionCount.compareTo(a.unreadSessionCount)
                if (a.device.online != b.device.online) return@Comparator if (a.device.online) -1 else 1
                val nameCmp = a.name.compareTo(b.name, ignoreCase = true)
                if (nameCmp != 0) return@Comparator nameCmp
                a.id.compareTo(b.id)
            },
        )
    }

    fun compareTopics(
        lhsPinned: Boolean,
        lhsPinnedAt: Long,
        lhsCreated: Double,
        lhsActivity: Double,
        lhsId: String,
        rhsPinned: Boolean,
        rhsPinnedAt: Long,
        rhsCreated: Double,
        rhsActivity: Double,
        rhsId: String,
        preference: TopicSortPreference,
    ): Int {
        if (lhsPinned != rhsPinned) return if (lhsPinned) -1 else 1
        if (lhsPinned && rhsPinned) {
            if (lhsPinnedAt != rhsPinnedAt) return rhsPinnedAt.compareTo(lhsPinnedAt)
            return lhsId.compareTo(rhsId)
        }
        return when (preference) {
            TopicSortPreference.CREATED_ASC -> {
                if (lhsCreated != rhsCreated) lhsCreated.compareTo(rhsCreated)
                else if (lhsActivity != rhsActivity) lhsActivity.compareTo(rhsActivity)
                else lhsId.compareTo(rhsId)
            }
            TopicSortPreference.CREATED_DESC -> {
                if (lhsCreated != rhsCreated) rhsCreated.compareTo(lhsCreated)
                else if (lhsActivity != rhsActivity) rhsActivity.compareTo(lhsActivity)
                else lhsId.compareTo(rhsId)
            }
            TopicSortPreference.RECENT -> {
                if (lhsActivity != rhsActivity) rhsActivity.compareTo(lhsActivity)
                else if (lhsCreated != rhsCreated) rhsCreated.compareTo(lhsCreated)
                else lhsId.compareTo(rhsId)
            }
        }
    }
}

enum class NodeAction {
    CHANGES, WORKSPACE, ATTACHMENT, TERMINAL;

    fun unavailableReason(device: DeviceInfo?): String? {
        if (device == null || device.revoked) return L("设备未配对", "Device not paired")
        if (!device.online) return L("设备离线", "Device offline")
        val node = device.node ?: return L("请升级电脑端 Lever", "Please update Lever on desktop")
        if (!node.supportsChat) return L("请升级电脑端 Lever", "Please update Lever on desktop")
        val feature = when (this) {
            CHANGES -> "git_v1"
            WORKSPACE, ATTACHMENT -> "fs_v1"
            TERMINAL -> "terminal_v1"
        }
        if (feature !in node.features) return L("请升级电脑端 Lever 以使用此功能", "Please update Lever on desktop to use this feature")
        return when (this) {
            TERMINAL -> when {
                node.accessLevel != "admin" -> L("需要电脑端授予管理员权限", "Requires Admin permission on desktop")
                node.readOnlyFs == true -> L("设备当前为只读", "Device is currently read-only")
                device.draining || node.draining == true -> L("设备正在停止接受新任务", "Device is draining and not accepting new tasks")
                else -> null
            }
            WORKSPACE, ATTACHMENT -> if (node.accessLevel in setOf("workspace", "admin")) null else L("需要电脑端授予工作区权限", "Requires Workspace permission on desktop")
            CHANGES -> if (node.accessLevel in setOf("chat", "workspace", "admin")) null else L("需要电脑端授予对话权限", "Requires Chat permission on desktop")
        }
    }
}

object LeverDate {
    private val tsCache = ConcurrentHashMap<String, Double>()
    private val timeOnly = DateTimeFormatter.ofPattern("HH:mm", Locale.US)
    private val monthDay = DateTimeFormatter.ofPattern("M/d", Locale.US)

    fun isoNow(): String = Instant.now().toString()

    fun parse(raw: String?): Instant? {
        if (raw.isNullOrBlank()) return null
        return runCatching { Instant.parse(raw.trim()) }.getOrNull()
    }

    fun timestamp(raw: String?): Double {
        if (raw.isNullOrBlank()) return 0.0
        tsCache[raw]?.let { return it }
        val instant = parse(raw)
        val ts = instant?.let { it.epochSecond + it.nano / 1_000_000_000.0 } ?: 0.0
        if (tsCache.size > 4096) tsCache.clear()
        tsCache[raw] = ts
        return ts
    }

    fun compact(raw: String?): String {
        val instant = parse(raw) ?: return ""
        val zone = ZoneId.systemDefault()
        val zdt = instant.atZone(zone)
        val today = LocalDate.now(zone)
        return when (zdt.toLocalDate()) {
            today -> timeOnly.format(zdt)
            today.minusDays(1) -> L("昨天", "Yesterday")
            else -> monthDay.format(zdt)
        }
    }
}

object LeverDuration {
    fun format(elapsedSeconds: Double): String? {
        if (!elapsedSeconds.isFinite() || elapsedSeconds < 0.0) return null
        val total = floor(elapsedSeconds).toInt()
        val parts = mutableListOf<String>()
        if (total >= 3600) parts.add(L("${total / 3600} 小时", "${total / 3600}h"))
        if (total >= 60) parts.add(L("${(total / 60) % 60} 分", "${(total / 60) % 60}m"))
        parts.add(L("${total % 60} 秒", "${total % 60}s"))
        return parts.joinToString(" ")
    }
}

fun formatByteSize(bytes: Long?): String {
    if (bytes == null || bytes <= 0L) return ""
    if (bytes < 1024L) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024.0) return String.format(Locale.US, "%.0f KB", kb)
    return String.format(Locale.US, "%.1f MB", kb / 1024.0)
}

fun formatEffortLabel(raw: String): String = when (raw.trim().lowercase(Locale.ROOT)) {
    "default" -> "Default"
    "none" -> "None"
    "off" -> "Off"
    "minimal" -> "Minimal"
    "low" -> "Low"
    "medium", "med" -> "Medium"
    "high" -> "High"
    "xhigh", "extra_high", "extra-high", "extra high" -> "XHigh"
    "max" -> "Max"
    "ultra" -> "Ultra"
    "persistent" -> "Persistent"
    else -> raw.replaceFirstChar { it.titlecase(Locale.ROOT) }
}

private val KNOWN_MODEL_VENDORS = setOf(
    "openai", "anthropic", "google", "deepseek", "xai", "x-ai",
    "meta", "meta-llama", "mistral", "mistralai", "qwen", "zhipu", "moonshot", "moonshotai",
)
private val MODEL_FAMILY_PREFIXES = listOf("chatgpt", "deepseek", "claude", "gemini", "gpt")
private val MODEL_ACRONYMS = setOf("ai", "api", "oss", "vl", "hd", "xl", "llm")
private val LOWER_SLUG_REGEX = Regex("^[a-z0-9][a-z0-9._\\[\\]-]*$")

fun compactModelDisplayName(raw: String): String {
    var working = raw.trim()
    if (working.isEmpty()) return working

    val slash = working.lastIndexOf('/')
    if (slash > 0) {
        val vendor = working.substring(0, slash).lowercase(Locale.ROOT)
        val tail = working.substring(slash + 1).trim()
        if (tail.isNotEmpty() && vendor in KNOWN_MODEL_VENDORS) {
            working = tail
        }
    }

    val lower = working.lowercase(Locale.ROOT)
    var strippedPrefix = false
    for (prefix in MODEL_FAMILY_PREFIXES) {
        if (lower.startsWith(prefix) && working.length > prefix.length) {
            val sep = working[prefix.length]
            if (sep == '-' || sep == '_' || sep == ' ') {
                val remainder = working.substring(prefix.length).trimStart('-', '_', ' ')
                if (remainder.isNotEmpty()) {
                    working = remainder
                    strippedPrefix = true
                    break
                }
            }
        }
    }

    val isSlug = !working.contains(' ') && working.contains('-')
    val isLowerSlug = isSlug && working == working.lowercase(Locale.ROOT)
    val isLowerSingle = strippedPrefix && !working.contains(' ') && working == working.lowercase(Locale.ROOT)
    if ((strippedPrefix && isSlug) || isLowerSingle || (isLowerSlug && LOWER_SLUG_REGEX.matches(working))) {
        val rawTokens = working.split('-').filter { it.isNotEmpty() }
        val merged = mutableListOf<String>()
        var i = 0
        while (i < rawTokens.size) {
            val cur = rawTokens[i]
            val prevIsNumber = merged.lastOrNull()?.all { it.isDigit() } == true
            if (i + 1 < rawTokens.size && !prevIsNumber && cur.length == 1 && cur[0].isDigit()) {
                val next = rawTokens[i + 1]
                val bracket = next.indexOf('[')
                if ((next.length == 1 && next[0].isDigit()) ||
                    (bracket == 1 && next[0].isDigit())
                ) {
                    merged.add("$cur.$next")
                    i += 2
                    continue
                }
            }
            merged.add(cur)
            i++
        }
        val formatted = merged.map { token ->
            val lt = token.lowercase(Locale.ROOT)
            when {
                lt in MODEL_ACRONYMS -> lt.uppercase(Locale.ROOT)
                lt.length >= 2 && lt[0] == 'o' && lt.drop(1).all { it.isDigit() } -> lt
                token == lt && token.length >= 2 && token[0].isLetter() &&
                    token[1].isDigit() && token.drop(1).all { it.isDigit() || it == '.' } ->
                    token[0].uppercaseChar() + token.drop(1)
                token[0].isDigit() -> token
                token == lt -> token.replaceFirstChar { it.titlecase(Locale.ROOT) }
                else -> token
            }
        }
        val joined = formatted.joinToString(" ")
        if (joined.isNotEmpty()) return joined
    }
    return working
}

fun stripMarkdownPreview(raw: String): String {
    if (raw.isEmpty()) return ""
    val cleaned = buildList {
        raw.lineSequence().forEach { line ->
            var s = line.trim()
            while (s.isNotEmpty() && s[0] in charArrayOf('#', '>', '-', '*')) {
                s = s.drop(1).trimStart()
            }
            if (s.isNotEmpty() && !s.startsWith("```")) add(s)
        }
    }
    return cleaned.joinToString(" ").replace("**", "").replace("`", "")
}

fun isExecutingRunStatus(status: String?): Boolean =
    status in setOf("starting", "running", "cancelling")

fun isActiveRunStatus(status: String?): Boolean =
    status in setOf("starting", "running", "waiting_user", "cancelling", "unknown")

fun blocksClearingRunStatus(status: String?): Boolean =
    status in setOf("starting", "running", "waiting_user", "cancelling", "unknown", "queued")

fun runStatusPriority(status: String?): Int = when (status) {
    "waiting_user" -> 6
    "running" -> 5
    "starting" -> 4
    "cancelling" -> 3
    "unknown" -> 2
    "queued" -> 1
    "paused" -> 0
    else -> -1
}

fun runStatusLabel(status: String?): String = when (status) {
    "sending" -> L("发送中…", "Sending…")
    "starting" -> L("启动中", "Starting")
    "running" -> L("运行中", "Running")
    "waiting_user" -> L("等你审批", "Needs approval")
    "cancelling" -> L("停止中", "Stopping")
    "queued" -> L("排队中", "Queued")
    "paused" -> L("已暂停", "Paused")
    "completed" -> L("已完成", "Completed")
    "failed" -> L("执行失败", "Failed")
    "interrupted", "cancelled" -> L("已停止", "Stopped")
    "unknown" -> L("需确认", "Needs check")
    "unverifiable" -> L("结果待确认", "Unverified")
    "pending" -> L("等待确认", "Pending")
    "answered" -> L("已处理", "Answered")
    else -> status.orEmpty()
}
