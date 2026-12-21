package app.lever.mobile

import app.lever.mobile.model.DeviceInfo
import app.lever.mobile.model.PeerNodeInfo
import app.lever.mobile.model.WorkspaceAPI
import app.lever.mobile.model.WorkspaceRoot
import app.lever.mobile.ui.chat.ChatLinkDestination
import app.lever.mobile.ui.chat.ChatLinkResolver
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ChatLinkResolverTest {
    @Test
    fun classifiesWebSystemAnchorUnsafeAndFileLinks() {
        assertEquals(ChatLinkDestination.Web("https://example.com/a"), ChatLinkResolver.classify("https://example.com/a"))
        assertEquals(ChatLinkDestination.Web("https://cdn.example.com/x.png"), ChatLinkResolver.classify("//cdn.example.com/x.png"))
        assertEquals(ChatLinkDestination.System("mailto:a@example.com"), ChatLinkResolver.classify("mailto:a@example.com"))
        assertEquals(ChatLinkDestination.Anchor("section-1"), ChatLinkResolver.classify("#section-1"))
        assertEquals(ChatLinkDestination.Unsupported, ChatLinkResolver.classify("javascript:alert(1)"))
        assertEquals(ChatLinkDestination.Unsupported, ChatLinkResolver.classify("data:text/html,hi"))
        assertEquals(ChatLinkDestination.Unsupported, ChatLinkResolver.classify("slack://open"))
        assertEquals(ChatLinkDestination.Unsupported, ChatLinkResolver.classify("file://evil.com/etc/passwd"))

        val fileDest = ChatLinkResolver.classify("file:///fixtures/.gemini/antigravity-cli/brain/abc/plan.md#L12-L20")
        assertTrue(fileDest is ChatLinkDestination.File)
        val target = (fileDest as ChatLinkDestination.File).target
        assertEquals("/fixtures/.gemini/antigravity-cli/brain/abc/plan.md", target.path)
        assertEquals(12, target.line)
        assertFalse(target.isExplicitDirectory)
    }

    @Test
    fun parsesPercentEncodingWindowsDrivesAndLineSuffixes() {
        val percent = ChatLinkResolver.parseFileTarget("file:///fixtures/100%25%20done.md:42:7")!!
        assertEquals("/fixtures/100% done.md", percent.path)
        assertEquals(42, percent.line)
        assertEquals(7, percent.column)

        val win = ChatLinkResolver.parseFileTarget("file:///C:/repo/src/main.ts:18")!!
        assertEquals("C:/repo/src/main.ts", win.path)
        assertEquals(18, win.line)

        val sandbox = ChatLinkResolver.parseFileTarget("sandbox:///tmp/demo.html")!!
        assertEquals("/tmp/demo.html", sandbox.path)
        assertTrue(sandbox.isHtml)

        val localhost = ChatLinkResolver.parseFileTarget("file://localhost/tmp/dir/")!!
        assertEquals("/tmp/dir/", localhost.path)
        assertTrue(localhost.isExplicitDirectory)
    }

    @Test
    fun resolvesWorkspaceLongestRootAndHomeExpansion() {
        val fakeHome = listOf("", "Users", "demo").joinToString("/")
        val roots = listOf(
            WorkspaceRoot(id = "r1", path = "$fakeHome/code"),
            WorkspaceRoot(id = "r2", path = "$fakeHome/code/lever"),
        )
        val nested = ChatLinkResolver.parseFileTarget("$fakeHome/code/lever/internal/app.go#L9")!!
        val resolved = ChatLinkResolver.resolveWorkspaceTarget(nested, roots, primaryRootId = "r1")!!
        assertEquals("r2", resolved.root.id)
        assertEquals("internal/app.go", resolved.path)
        assertEquals(9, resolved.line)

        val homeRel = ChatLinkResolver.parseFileTarget("~/code/lever/README.md")!!
        val homeResolved = ChatLinkResolver.resolveWorkspaceTarget(homeRel, roots, primaryRootId = "r1")!!
        assertEquals("r2", homeResolved.root.id)
        assertEquals("README.md", homeResolved.path)

        val outside = ChatLinkResolver.parseFileTarget("/fixtures/.gemini/antigravity-cli/brain/conv-1/plan.md")!!
        assertNull(ChatLinkResolver.resolveWorkspaceTarget(outside, roots, primaryRootId = "r2"))
        assertEquals(
            "/fixtures/.gemini/antigravity-cli/brain/conv-1/plan.md",
            ChatLinkResolver.resolveHostTarget(outside),
        )
    }

    @Test
    fun normalizesHostPathsBreadcrumbsAndDocumentRelativeLinks() {
        assertEquals("~/.claude/plans/p.md", ChatLinkResolver.normalizeHostPath("~/.claude/./plans/x/../p.md"))
        assertNull(ChatLinkResolver.normalizeHostPath("~/../secret.txt"))
        assertNull(ChatLinkResolver.normalizeHostPath("//server/share/a.md"))
        assertEquals("/fixtures/.gemini", ChatLinkResolver.hostParentDirectory("/fixtures/.gemini/antigravity-cli"))
        assertEquals("/", ChatLinkResolver.hostParentDirectory("/notes.md"))
        assertEquals("C:/", ChatLinkResolver.hostParentDirectory("C:/plan.md"))
        assertEquals("/fixtures/brain/other.md", ChatLinkResolver.joinHostPath("/fixtures/brain/c1", "../other.md"))

        val crumbs = ChatLinkResolver.hostBreadcrumbs("/fixtures/brain")
        assertEquals(listOf("/" to "/", "fixtures" to "/fixtures", "brain" to "/fixtures/brain"), crumbs)

        val hostRoot = WorkspaceRoot.host("/fixtures/.gemini/antigravity-cli/brain/c1")
        assertTrue(hostRoot.isHost)
        val hostDoc = "/fixtures/.gemini/antigravity-cli/brain/c1/plan.md"
        assertEquals(
            "/fixtures/.gemini/antigravity-cli/brain/c1/arch.png",
            ChatLinkResolver.resolveDocumentRelativePath(hostRoot, hostDoc, "./arch.png"),
        )
        assertEquals(
            "/fixtures/.gemini/antigravity-cli/brain/c2/spec.md",
            ChatLinkResolver.resolveDocumentRelativePath(hostRoot, hostDoc, "../c2/spec.md"),
        )
        assertEquals(
            "/fixtures/code/lever/a.go",
            ChatLinkResolver.resolveDocumentRelativePath(hostRoot, hostDoc, "file:///fixtures/code/lever/a.go#L10"),
        )

        val wsRoot = WorkspaceRoot(id = "r1", path = "/fixtures/code/lever")
        assertNull(ChatLinkResolver.resolveDocumentRelativePath(wsRoot, "docs/spec.md", "../../../etc/passwd"))
        assertEquals(
            "assets/banner.png",
            ChatLinkResolver.resolveDocumentRelativePath(wsRoot, "docs/spec.md", "/assets/banner.png"),
        )
        assertEquals(
            "/fixtures/.gemini/antigravity-cli/brain/c1/plan.md",
            ChatLinkResolver.resolveDocumentRelativePath(wsRoot, "docs/spec.md", "file:///fixtures/.gemini/antigravity-cli/brain/c1/plan.md"),
        )
    }

    @Test
    fun formatsHostFileApiPathsAndChecksFeatureFlag() {
        assertEquals(
            "/api/nodes/dev-1/host-file?path=%2Ftmp%2Fmy%20plan.md",
            WorkspaceAPI.hostFilePath("dev-1", "/tmp/my plan.md"),
        )
        assertEquals(
            "/api/nodes/dev-1/host-files?path=%2Ftmp%2Fdir",
            WorkspaceAPI.hostFilesPath("dev-1", "/tmp/dir"),
        )
        assertEquals(
            "/api/nodes/dev-1/host-file?path=%2Ftmp%2Fa.png&raw=true",
            WorkspaceAPI.rawHostFileBinaryPath("dev-1", "/tmp/a.png"),
        )

        val supported = DeviceInfo(id = "d1", node = PeerNodeInfo(features = listOf("peer_v1", "host_files_v1")))
        val legacy = DeviceInfo(id = "d2", node = PeerNodeInfo(features = listOf("peer_v1")))
        assertTrue(supported.supportsHostFiles)
        assertFalse(legacy.supportsHostFiles)
    }

    @Test
    fun previewAssetPathPreservesMultiDirPrototypesAndHomeWebAssetsWhileBlockingSecrets() {
        // Multi-directory workspace prototype assets (including parent `../` and non-standard extensions) stay allowed.
        assertEquals(
            "shared/theme.css",
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__rel__/shared/theme.css",
                "/__rel__/pages/demo.html",
            ),
        )
        assertEquals(
            "shared/schema.proto",
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__rel__/shared/schema.proto",
                "/__rel__/pages/demo.html",
            ),
        )
        assertEquals(
            "shared/.env.example",
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__rel__/shared/.env.example",
                "/__rel__/pages/demo.html",
            ),
        )
        // Sensitive workspace files stay blocked.
        assertNull(
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__rel__/.env",
                "/__rel__/pages/demo.html",
            ),
        )
        assertNull(
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__rel__/.git/config",
                "/__rel__/pages/demo.html",
            ),
        )
        // HTML directly in $HOME (`~/demo.html`) can load sibling web assets while blocking dotfiles and personal docs.
        assertEquals(
            "~/style.css",
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__home__/style.css",
                "/__home__/demo.html",
            ),
        )
        assertNull(
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__home__/notes.txt",
                "/__home__/demo.html",
            ),
        )
        assertNull(
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__home__/.ssh/id_rsa",
                "/__home__/demo.html",
            ),
        )
        // Filesystem root `/` never exposes sibling files.
        assertNull(
            app.lever.mobile.ui.chat.resolveAndroidPreviewAssetPathStrings(
                "/__abs__/etc/passwd",
                "/__abs__/demo.html",
            ),
        )
    }
}
