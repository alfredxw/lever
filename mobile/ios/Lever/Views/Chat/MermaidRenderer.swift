import CryptoKit
import SwiftUI
import UIKit
import WebKit

// MARK: - Rendered Mermaid Artifact

struct MermaidRenderedDiagram: @unchecked Sendable {
    let svg: String
    let naturalSize: CGSize
    let title: String?
    let previewImage: UIImage?
}

private final class MermaidCacheBox: NSObject {
    let value: MermaidRenderedDiagram
    init(_ value: MermaidRenderedDiagram) { self.value = value }
}

// MARK: - Singleton Offscreen Offline Mermaid Engine (Mermaid 12.3.0)

@MainActor
final class MermaidRenderEngine: NSObject, WKNavigationDelegate {
    static let shared = MermaidRenderEngine()

    private let cache: NSCache<NSString, MermaidCacheBox> = {
        let c = NSCache<NSString, MermaidCacheBox>()
        c.countLimit = 96
        c.totalCostLimit = 48 * 1024 * 1024
        return c
    }()

    private var webView: WKWebView?
    private var isReady = false
    private var readyContinuations: [CheckedContinuation<Void, Error>] = []
    private var nextRenderSeq = 0

    // Serial queue because Mermaid's global configuration mutates per theme.
    private var serialTail: Task<Void, Never>?

    private override init() {
        super.init()
    }

    func cached(code: String, isDark: Bool) -> MermaidRenderedDiagram? {
        cache.object(forKey: cacheKey(code: code, isDark: isDark))?.value
    }

    func render(code: String, isDark: Bool) async throws -> MermaidRenderedDiagram {
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw LeverCoreError.message(L("Mermaid 图表内容为空", "Mermaid diagram is empty"))
        }
        let key = cacheKey(code: trimmed, isDark: isDark)
        if let hit = cache.object(forKey: key) {
            return hit.value
        }

        return try await enqueueSerial { [self] in
            if let hit = cache.object(forKey: key) {
                return hit.value
            }
            try await ensureReady()
            guard let web = webView else {
                throw LeverCoreError.message(L("Mermaid 渲染引擎未就绪", "Mermaid renderer is not ready"))
            }

            nextRenderSeq &+= 1
            let renderId = "lever-mmd-\(nextRenderSeq)"
            let theme = isDark ? "dark" : "neutral"
            let bgHex = isDark ? "#1a1a1e" : "#ffffff"

            let raw = try await web.callAsyncJavaScript(
                Self.renderFunctionBody,
                arguments: [
                    "source": trimmed,
                    "theme": theme,
                    "renderId": renderId,
                    "bgHex": bgHex,
                ],
                in: nil,
                contentWorld: .page
            )

            guard let dict = raw as? [String: Any],
                  let svg = dict["svg"] as? String,
                  !svg.isEmpty else {
                let errDict = raw as? [String: Any]
                let errMsg: String
                switch errDict?["errorCode"] as? String {
                case "not_loaded":
                    errMsg = L("Mermaid 库未加载", "Mermaid library not loaded")
                case "empty_svg":
                    errMsg = L("Mermaid 未输出图形", "Mermaid produced no output")
                case "invalid_svg":
                    errMsg = L("无效的 SVG 输出", "Invalid SVG output")
                default:
                    errMsg = errDict?["error"] as? String ?? L("无法解析 Mermaid 图表", "Failed to parse Mermaid diagram")
                }
                throw LeverCoreError.message(errMsg)
            }

            let w = (dict["width"] as? NSNumber)?.doubleValue ?? 600
            let h = (dict["height"] as? NSNumber)?.doubleValue ?? 360
            let naturalSize = CGSize(width: max(40, w), height: max(40, h))
            let title = (dict["title"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)

            var previewImage: UIImage? = nil
            var imageByteCost = 0
            if let pngBase64 = dict["pngBase64"] as? String, !pngBase64.isEmpty {
                let decodedPair: (UIImage, Int)? = await Task.detached(priority: .userInitiated) {
                    guard let data = Data(base64Encoded: pngBase64),
                          let rawImg = UIImage(data: data) else { return nil }
                    let img = rawImg.preparingForDisplay() ?? rawImg
                    let pixels = Int(max(1, img.size.width * img.scale) * max(1, img.size.height * img.scale))
                    return (img, max(data.count, pixels * 4))
                }.value
                if let decodedPair {
                    previewImage = decodedPair.0
                    imageByteCost = decodedPair.1
                }
            }
            if previewImage == nil {
                if let fallback = await snapshotFallback(svg: svg, size: naturalSize, isDark: isDark) {
                    previewImage = fallback
                    let pixels = Int(max(1, fallback.size.width * fallback.scale) * max(1, fallback.size.height * fallback.scale))
                    imageByteCost = pixels * 4
                }
            }

            let artifact = MermaidRenderedDiagram(
                svg: svg,
                naturalSize: naturalSize,
                title: title?.isEmpty == false ? title : nil,
                previewImage: previewImage
            )
            let cost = svg.utf8.count + imageByteCost
            cache.setObject(MermaidCacheBox(artifact), forKey: key, cost: max(1024, cost))
            return artifact
        }
    }

    func renderExportPNG(svg: String, size: CGSize, isDark: Bool) async -> Data? {
        do {
            return try await enqueueSerial { [self] in
                try await ensureReady()
                guard let web = webView else { return nil }
                let bgHex = isDark ? "#141417" : "#ffffff"
                let raw = try await web.callAsyncJavaScript(
                    Self.rasterizeFunctionBody,
                    arguments: [
                        "svg": svg,
                        "width": Double(size.width),
                        "height": Double(size.height),
                        "bgHex": bgHex,
                        "maxDim": 2800.0,
                        "padding": 24.0,
                    ],
                    in: nil,
                    contentWorld: .page
                )
                if let b64 = raw as? String, !b64.isEmpty, let data = Data(base64Encoded: b64) {
                    return data
                }
                if let img = await snapshotFallback(svg: svg, size: size, isDark: isDark) {
                    return img.pngData()
                }
                return nil
            }
        } catch {
            return nil
        }
    }

    private func enqueueSerial<T: Sendable>(_ work: @escaping @MainActor () async throws -> T) async throws -> T {
        let prev = serialTail
        let task = Task<T, Error> { @MainActor in
            if let prev { await prev.value }
            try Task.checkCancellation()
            return try await work()
        }
        serialTail = Task { @MainActor in
            _ = try? await task.value
        }
        return try await task.value
    }

    private func ensureReady() async throws {
        if let wv = webView, wv.superview == nil, let window = Self.activeWindow() {
            window.insertSubview(wv, at: 0)
        }
        if isReady, webView != nil { return }
        if webView == nil {
            guard let mermaidURL = Bundle.main.url(forResource: "mermaid.min", withExtension: "js") else {
                throw LeverCoreError.message(L("当前安装包未包含离线 Mermaid 渲染脚本", "Offline Mermaid renderer script is missing from this build"))
            }
            let scriptSource = try await Task.detached(priority: .userInitiated) {
                try String(contentsOf: mermaidURL, encoding: .utf8)
            }.value

            let config = WKWebViewConfiguration()
            config.websiteDataStore = .nonPersistent()
            config.defaultWebpagePreferences.allowsContentJavaScript = true

            let controller = WKUserContentController()
            controller.addUserScript(WKUserScript(
                source: scriptSource,
                injectionTime: .atDocumentStart,
                forMainFrameOnly: true,
                in: .page
            ))
            config.userContentController = controller

            let wv = WKWebView(frame: CGRect(x: 0, y: 0, width: 1024, height: 768), configuration: config)
            wv.navigationDelegate = self
            wv.isOpaque = false
            wv.backgroundColor = .clear
            wv.scrollView.backgroundColor = .clear
            wv.alpha = 0.001
            wv.isUserInteractionEnabled = false
            if let window = Self.activeWindow() {
                window.insertSubview(wv, at: 0)
            }
            webView = wv
            wv.loadHTMLString(Self.hostHTML, baseURL: URL(string: "https://mermaid.lever.invalid/"))
        }

        try await withCheckedThrowingContinuation { continuation in
            if isReady {
                continuation.resume()
            } else {
                readyContinuations.append(continuation)
            }
        }
    }

    private func resetEngine(with error: Error? = nil) {
        isReady = false
        webView?.removeFromSuperview()
        webView?.navigationDelegate = nil
        webView = nil
        let waiting = readyContinuations
        readyContinuations.removeAll()
        if let error {
            for c in waiting { c.resume(throwing: error) }
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard webView === self.webView else { return }
        isReady = true
        let waiting = readyContinuations
        readyContinuations.removeAll()
        for c in waiting { c.resume() }
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        guard webView === self.webView else { return }
        resetEngine(with: error)
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        guard webView === self.webView else { return }
        resetEngine(with: error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        guard webView === self.webView else { return }
        resetEngine(with: LeverCoreError.message(L("Mermaid 渲染进程已重置", "Mermaid rendering process was reset")))
    }

    func webView(
        _ webView: WKWebView,
        decidePolicyFor navigationAction: WKNavigationAction,
        decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void
    ) {
        guard let url = navigationAction.request.url else {
            decisionHandler(.cancel)
            return
        }
        let scheme = url.scheme?.lowercased() ?? ""
        if scheme == "about" || url.host == "mermaid.lever.invalid" {
            decisionHandler(.allow)
        } else {
            decisionHandler(.cancel)
        }
    }

    /// Fallback snapshotter if a diagram uses HTML foreignObject that blocks Canvas serialization.
    private func snapshotFallback(svg: String, size: CGSize, isDark: Bool) async -> UIImage? {
        guard let hostWindow = Self.activeWindow() else { return nil }
        let maxW: CGFloat = 1200
        let scale = min(1.0, maxW / max(size.width, 1))
        let targetW = max(120, ceil(size.width * scale))
        let targetH = max(80, ceil(size.height * scale))

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.defaultWebpagePreferences.allowsContentJavaScript = false
        let snapWeb = WKWebView(frame: CGRect(x: 0, y: 0, width: targetW, height: targetH), configuration: config)
        snapWeb.isOpaque = false
        snapWeb.backgroundColor = .clear
        snapWeb.scrollView.backgroundColor = .clear
        snapWeb.alpha = 0.01
        snapWeb.isUserInteractionEnabled = false
        hostWindow.addSubview(snapWeb)
        defer { snapWeb.removeFromSuperview() }

        let bg = isDark ? "#1a1a1e" : "#ffffff"
        let doc = """
        <!doctype html><html><head><meta charset="utf-8"><style>
        html,body{margin:0;padding:0;background:\(bg);overflow:hidden;width:\(targetW)px;height:\(targetH)px;}
        svg{display:block;width:100%;height:100%;}
        </style></head><body>\(svg)</body></html>
        """
        let loaded = await withCheckedContinuation { (cont: CheckedContinuation<Bool, Never>) in
            let delegate = OneShotNavigationDelegate { ok in cont.resume(returning: ok) }
            objc_setAssociatedObject(snapWeb, &Self.delegateAssocKey, delegate, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)
            snapWeb.navigationDelegate = delegate
            snapWeb.loadHTMLString(doc, baseURL: nil)
        }
        guard loaded else { return nil }
        try? await Task.sleep(for: .milliseconds(80))
        let cfg = WKSnapshotConfiguration()
        cfg.rect = CGRect(x: 0, y: 0, width: targetW, height: targetH)
        cfg.snapshotWidth = NSNumber(value: Double(targetW))
        return try? await snapWeb.takeSnapshot(configuration: cfg)
    }

    private static var delegateAssocKey: UInt8 = 0

    private static func activeWindow() -> UIWindow? {
        for scene in UIApplication.shared.connectedScenes {
            if let ws = scene as? UIWindowScene,
               let key = ws.windows.first(where: \.isKeyWindow) ?? ws.windows.first {
                return key
            }
        }
        return nil
    }

    private func cacheKey(code: String, isDark: Bool) -> NSString {
        var hash: UInt64 = 14_695_981_039_346_656_037
        for b in code.utf8 {
            hash ^= UInt64(b)
            hash &*= 1_099_511_628_211
        }
        return "\(isDark ? "d" : "l"):\(code.utf8.count):\(hash)" as NSString
    }

    private static let hostHTML = """
    <!doctype html>
    <html>
    <head>
      <meta charset="utf-8">
      <meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:;">
      <style>
        html, body { margin: 0; padding: 0; background: transparent; }
        #stage { position: fixed; left: 0; top: 0; visibility: hidden; }
      </style>
    </head>
    <body><div id="stage"></div></body>
    </html>
    """

    private static let renderFunctionBody = """
    if (typeof window.mermaid === 'undefined') {
      return { errorCode: 'not_loaded' };
    }
    try {
      const defaults = (window.mermaid.mermaidAPI && window.mermaid.mermaidAPI.defaultConfig && window.mermaid.mermaidAPI.defaultConfig.secure) || [];
      window.mermaid.initialize({
        startOnLoad: false,
        securityLevel: 'strict',
        htmlLabels: false,
        secure: Array.from(new Set([...defaults, 'htmlLabels', 'themeCSS'])),
        maxTextSize: 100000,
        maxEdges: 500,
        suppressErrorRendering: true,
        theme: theme,
        fontFamily: '-apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Helvetica Neue", sans-serif',
        flowchart: { htmlLabels: false, useMaxWidth: false },
        sequence: { useMaxWidth: false },
        gantt: { useMaxWidth: false },
        er: { useMaxWidth: false },
        class: { useMaxWidth: false },
        state: { useMaxWidth: false }
      });

      const stage = document.getElementById('stage');
      stage.innerHTML = '';
      const rendered = await window.mermaid.render(renderId, source, stage);
      const rawSvg = rendered && rendered.svg ? rendered.svg : '';
      stage.innerHTML = '';
      if (!rawSvg) {
        return { errorCode: 'empty_svg' };
      }

      const parser = new DOMParser();
      const doc = parser.parseFromString(rawSvg, 'text/html');
      const chart = doc.querySelector('svg');
      if (!chart) {
        return { errorCode: 'invalid_svg' };
      }

      let w = 0, h = 0;
      const vb = chart.viewBox && chart.viewBox.baseVal;
      if (vb && vb.width > 0 && vb.height > 0) {
        w = vb.width;
        h = vb.height;
      } else {
        w = parseFloat(chart.getAttribute('width')) || 640;
        h = parseFloat(chart.getAttribute('height')) || 360;
      }
      w = Math.max(40, Math.ceil(w));
      h = Math.max(40, Math.ceil(h));
      chart.setAttribute('width', String(w));
      chart.setAttribute('height', String(h));
      if (!chart.getAttribute('viewBox')) {
        chart.setAttribute('viewBox', `0 0 ${w} ${h}`);
      }
      chart.style.removeProperty('max-width');
      if (!chart.getAttribute('style') || !chart.getAttribute('style').trim()) {
        chart.removeAttribute('style');
      }

      const titleEl = chart.querySelector(':scope > title');
      const title = titleEl ? (titleEl.textContent || '') : '';
      const markup = new XMLSerializer().serializeToString(chart);

      // Rasterize pure SVG to crisp Retina PNG offscreen via Canvas.
      let pngBase64 = '';
      try {
        const maxDim = 2200;
        const pad = 16;
        const scale = Math.min(3.0, maxDim / Math.max(w + pad * 2, h + pad * 2, 1));
        const cw = Math.max(1, Math.round((w + pad * 2) * scale));
        const ch = Math.max(1, Math.round((h + pad * 2) * scale));
        const img = new Image();
        img.decoding = 'async';
        const dataUrl = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(markup);
        await new Promise((resolve, reject) => {
          img.onload = resolve;
          img.onerror = reject;
          img.src = dataUrl;
        });
        const canvas = document.createElement('canvas');
        canvas.width = cw;
        canvas.height = ch;
        const ctx = canvas.getContext('2d');
        if (ctx) {
          ctx.fillStyle = bgHex;
          ctx.fillRect(0, 0, cw, ch);
          ctx.drawImage(img, pad * scale, pad * scale, w * scale, h * scale);
          const pngUrl = canvas.toDataURL('image/png');
          const prefix = 'data:image/png;base64,';
          if (pngUrl.startsWith(prefix)) {
            pngBase64 = pngUrl.slice(prefix.length);
          }
        }
      } catch (_) {
        pngBase64 = '';
      }

      return { svg: markup, width: w, height: h, title: title, pngBase64: pngBase64 };
    } catch (err) {
      return { error: String(err && err.message ? err.message : err) };
    }
    """

    private static let rasterizeFunctionBody = """
    try {
      const w = Math.max(40, width);
      const h = Math.max(40, height);
      const scale = Math.min(3.0, maxDim / Math.max(w + padding * 2, h + padding * 2, 1));
      const cw = Math.max(1, Math.round((w + padding * 2) * scale));
      const ch = Math.max(1, Math.round((h + padding * 2) * scale));
      const img = new Image();
      const dataUrl = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg);
      await new Promise((resolve, reject) => {
        img.onload = resolve;
        img.onerror = reject;
        img.src = dataUrl;
      });
      const canvas = document.createElement('canvas');
      canvas.width = cw;
      canvas.height = ch;
      const ctx = canvas.getContext('2d');
      if (!ctx) return '';
      ctx.fillStyle = bgHex;
      ctx.fillRect(0, 0, cw, ch);
      ctx.drawImage(img, padding * scale, padding * scale, w * scale, h * scale);
      const pngUrl = canvas.toDataURL('image/png');
      const prefix = 'data:image/png;base64,';
      return pngUrl.startsWith(prefix) ? pngUrl.slice(prefix.length) : '';
    } catch (_) {
      return '';
    }
    """
}

private final class OneShotNavigationDelegate: NSObject, WKNavigationDelegate {
    let onFinish: (Bool) -> Void
    private var completed = false

    init(_ onFinish: @escaping (Bool) -> Void) {
        self.onFinish = onFinish
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        guard !completed else { return }
        completed = true
        onFinish(true)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        guard !completed else { return }
        completed = true
        onFinish(false)
    }
}

// MARK: - Mobile-Adapted Inline Mermaid Card (Chat & Topic Messages)

struct MermaidDiagramCard: View {
    let code: String
    let isUserBubble: Bool
    var isIncomplete: Bool = false

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var rendered: MermaidRenderedDiagram?
    @State private var failed = false
    @State private var showSource = false
    @State private var wrapSource = false
    @State private var copied = false
    @State private var showZoomSheet = false
    @State private var retryCount = 0

    private var isDark: Bool { colorScheme == .dark }

    private struct RenderTaskKey: Hashable {
        let code: String
        let isDark: Bool
        let isIncomplete: Bool
        let retry: Int
    }

    private var activeRendered: MermaidRenderedDiagram? {
        if let rendered { return rendered }
        guard !isIncomplete else { return nil }
        let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        return MermaidRenderEngine.shared.cached(code: trimmed, isDark: isDark)
    }

    var body: some View {
        let resolvedDiagram = activeRendered
        VStack(alignment: .leading, spacing: 0) {
            headerBar(hasRendered: resolvedDiagram != nil)

            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)

            if isIncomplete || showSource || failed {
                sourceCodeView
            } else if let resolvedDiagram {
                diagramBody(resolvedDiagram)
            } else {
                HStack(spacing: 8) {
                    ProgressView()
                        .scaleEffect(0.72)
                        .tint(LeverTheme.inkSecondary)
                    Text(L("正在绘制 Mermaid 图表…", "Rendering Mermaid diagram…"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 18)
            }
        }
        .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
        .task(id: RenderTaskKey(code: code, isDark: isDark, isIncomplete: isIncomplete, retry: retryCount)) {
            guard !isIncomplete else { return }
            let trimmed = code.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty else {
                failed = true
                return
            }
            if let hit = MermaidRenderEngine.shared.cached(code: trimmed, isDark: isDark) {
                rendered = hit
                failed = false
                return
            }
            failed = false
            do {
                let result = try await MermaidRenderEngine.shared.render(code: trimmed, isDark: isDark)
                guard !Task.isCancelled else { return }
                rendered = result
                failed = false
            } catch {
                if !Task.isCancelled {
                    failed = true
                }
            }
        }
        .fullScreenCover(isPresented: $showZoomSheet) {
            if let resolvedDiagram = activeRendered {
                MermaidZoomSheet(
                    code: code,
                    svg: resolvedDiagram.svg,
                    naturalSize: resolvedDiagram.naturalSize,
                    title: resolvedDiagram.title
                )
            }
        }
    }

    private func headerBar(hasRendered: Bool) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 5) {
                Image(systemName: "point.3.connected.trianglepath.dotted")
                    .font(.system(size: 10.5, weight: .medium))
                Text("mermaid")
                    .font(.system(size: 11, weight: .medium, design: .monospaced))
            }
            .foregroundStyle(LeverTheme.inkTertiary)

            if isIncomplete {
                Text(L("生成中…", "Generating…"))
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
            } else if failed {
                Text(L("源码模式", "Source"))
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(LeverTheme.approvalAmber)
            }

            Spacer(minLength: 4)

            if !isIncomplete && hasRendered {
                Button {
                    Haptics.light()
                    beginInlineResize()
                    withAnimation(.easeInOut(duration: 0.16)) {
                        showSource.toggle()
                    }
                } label: {
                    HStack(spacing: 3) {
                        Image(systemName: showSource ? "rectangle.3.group" : "chevron.left.forwardslash.chevron.right")
                            .font(.system(size: 10.5, weight: .medium))
                        Text(showSource ? L("图表", "Diagram") : L("源码", "Source"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                }
                .buttonStyle(.plain)

                Button {
                    Haptics.light()
                    showZoomSheet = true
                } label: {
                    Image(systemName: "arrow.up.left.and.arrow.down.right")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 24, height: 22)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("全屏缩放图表", "Zoom diagram full screen"))
            } else if failed {
                Button {
                    Haptics.light()
                    retryCount &+= 1
                } label: {
                    Image(systemName: "arrow.clockwise")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 24, height: 22)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("重试渲染", "Retry rendering"))
            }

            if isIncomplete || showSource || failed {
                CodeBlockWrapToggleButton(
                    isWrapped: $wrapSource,
                    onBeforeToggle: {
                        beginInlineResize()
                    }
                )
            }

            Button {
                UIPasteboard.general.string = code
                Haptics.light()
                copied = true
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                    copied = false
                }
            } label: {
                HStack(spacing: 3.5) {
                    Image(systemName: copied ? "checkmark" : "doc.on.doc")
                        .font(.system(size: 10.5, weight: .medium))
                    Text(copied ? L("已复制", "Copied") : L("复制", "Copy"))
                        .font(.system(size: 11, weight: .medium))
                        .lineLimit(1)
                }
                .foregroundStyle(copied ? LeverTheme.runningEmerald : LeverTheme.inkSecondary)
                .padding(.vertical, 2.5)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .fixedSize()
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 5)
        .background(LeverTheme.surfacePill.opacity(0.68))
    }

    @ViewBuilder
    private func diagramBody(_ diagram: MermaidRenderedDiagram) -> some View {
        let aspect = max(0.25, diagram.naturalSize.width / max(diagram.naturalSize.height, 1))
        let screenWidth = UIScreen.main.bounds.width
        let containerWidth = max(240, screenWidth - 74)

        // Mobile readability adaptation:
        // Wide flowcharts / sequence diagrams (naturalWidth >> containerWidth) get crushed into
        // illegible 3pt labels if blindly shrunk to fit 310pt. Keep them at a readable minimum scale
        // inside a smooth horizontal ScrollView, while compact/portrait diagrams fit cleanly without scrolling.
        let needsHorizontalScroll = diagram.naturalSize.width > containerWidth * 1.45 && aspect > 1.35
        let displayWidth: CGFloat = needsHorizontalScroll
            ? max(containerWidth * 1.25, min(diagram.naturalSize.width * 0.82, containerWidth * 2.6))
            : min(containerWidth - 16, diagram.naturalSize.width)
        let rawDisplayHeight = displayWidth / aspect
        let maxInlineHeight: CGFloat = 380
        let finalHeight = min(maxInlineHeight, max(96, rawDisplayHeight))
        let finalWidth = rawDisplayHeight > maxInlineHeight ? finalHeight * aspect : displayWidth

        VStack(spacing: 0) {
            if let image = diagram.previewImage {
                if needsHorizontalScroll {
                    ScrollView(.horizontal, showsIndicators: true) {
                        Button {
                            Haptics.light()
                            showZoomSheet = true
                        } label: {
                            Image(uiImage: image)
                                .resizable()
                                .interpolation(.high)
                                .aspectRatio(contentMode: .fit)
                                .frame(width: finalWidth, height: finalHeight)
                                .padding(10)
                        }
                        .buttonStyle(.plain)
                    }
                    .frame(maxWidth: .infinity)
                    .background(isDark ? Color(red: 0.102, green: 0.102, blue: 0.118) : Color.white)
                } else {
                    Button {
                        Haptics.light()
                        showZoomSheet = true
                    } label: {
                        Image(uiImage: image)
                            .resizable()
                            .interpolation(.high)
                            .aspectRatio(contentMode: .fit)
                            .frame(maxWidth: .infinity)
                            .frame(height: finalHeight)
                            .padding(10)
                    }
                    .buttonStyle(.plain)
                    .background(isDark ? Color(red: 0.102, green: 0.102, blue: 0.118) : Color.white)
                }
            } else {
                // Vector WebView fallback if raster snapshot wasn't available
                MermaidInlineVectorFallback(svg: diagram.svg, isDark: isDark)
                    .frame(height: finalHeight)
                    .onTapGesture {
                        Haptics.light()
                        showZoomSheet = true
                    }
            }

            HStack(spacing: 4) {
                Image(systemName: needsHorizontalScroll ? "hand.draw" : "plus.magnifyingglass")
                    .font(.system(size: 10))
                Text(needsHorizontalScroll ? L("左右滑动查看 · 点击全屏缩放", "Scroll horizontally · Tap to zoom") : L("点击图表全屏缩放", "Tap diagram to zoom"))
                    .font(.system(size: 11))
                Spacer()
            }
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.horizontal, 11)
            .padding(.vertical, 5)
            .background(LeverTheme.surfaceElevated)
            .overlay(alignment: .top) {
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }
            .contentShape(Rectangle())
            .onTapGesture {
                Haptics.light()
                showZoomSheet = true
            }
        }
    }

    @ViewBuilder
    private var sourceCodeView: some View {
        if wrapSource {
            Text(verbatim: code)
                .font(.system(size: 12.5, design: .monospaced))
                .foregroundStyle(LeverTheme.inkPrimary)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: false, vertical: true)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(11)
                .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surfaceInset)
        } else {
            ScrollView(.horizontal, showsIndicators: false) {
                Text(verbatim: code)
                    .font(.system(size: 12.5, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .multilineTextAlignment(.leading)
                    .padding(11)
            }
            .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surfaceInset)
        }
    }
}

private struct MermaidInlineVectorFallback: UIViewRepresentable {
    let svg: String
    let isDark: Bool

    final class Coordinator {
        var lastKey: String?
    }

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.defaultWebpagePreferences.allowsContentJavaScript = false
        let wv = WKWebView(frame: .zero, configuration: config)
        wv.isOpaque = false
        wv.scrollView.isScrollEnabled = false
        wv.isUserInteractionEnabled = false
        let key = "\(isDark ? 1 : 0)|\(svg.utf8.count)|\(svg.hashValue)"
        context.coordinator.lastKey = key
        load(into: wv)
        return wv
    }

    func updateUIView(_ wv: WKWebView, context: Context) {
        let key = "\(isDark ? 1 : 0)|\(svg.utf8.count)|\(svg.hashValue)"
        guard context.coordinator.lastKey != key else { return }
        context.coordinator.lastKey = key
        load(into: wv)
    }

    private func load(into wv: WKWebView) {
        let bg = isDark ? "#1a1a1e" : "#ffffff"
        let html = """
        <!doctype html><html><head><meta charset="utf-8">
        <meta name="viewport" content="width=device-width,initial-scale=1">
        <style>html,body{margin:0;padding:8px;background:\(bg);display:flex;align-items:center;justify-content:center;width:100vw;height:100vh;box-sizing:border-box;overflow:hidden;}
        svg{max-width:100%;max-height:100%;width:auto;height:auto;}</style></head><body>\(svg)</body></html>
        """
        wv.loadHTMLString(html, baseURL: nil)
    }
}

// MARK: - Full-Screen Vector Zoomable Mermaid Sheet (Shared by Chat & Workspace Markdown)

struct MermaidZoomSheet: View {
    let code: String
    let svg: String
    let naturalSize: CGSize
    var title: String? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme
    @State private var showSource = false
    @State private var copied = false
    @State private var exportURL: URL?
    @State private var isExporting = false
    @State private var feedback: String?

    private var isDark: Bool { colorScheme == .dark }

    var body: some View {
        NavigationStack {
            Group {
                if showSource {
                    ScrollView([.vertical, .horizontal]) {
                        Text(verbatim: code)
                            .font(.system(size: 13, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .textSelection(.enabled)
                            .padding(16)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .background(LeverTheme.surface)
                } else {
                    MermaidVectorZoomWebView(svg: svg, naturalSize: naturalSize, isDark: isDark)
                        .ignoresSafeArea(.container, edges: .bottom)
                }
            }
            .navigationTitle(title?.isEmpty == false ? title! : L("Mermaid 图表", "Mermaid Diagram"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
                ToolbarItemGroup(placement: .primaryAction) {
                    Button {
                        Haptics.light()
                        showSource.toggle()
                    } label: {
                        Image(systemName: showSource ? "rectangle.3.group" : "chevron.left.forwardslash.chevron.right")
                            .font(.system(size: 14, weight: .medium))
                    }
                    .accessibilityLabel(showSource ? L("查看图表", "View diagram") : L("查看源码", "View source"))

                    Menu {
                        Button {
                            UIPasteboard.general.string = code
                            Haptics.light()
                            copied = true
                            feedback = L("已复制 Mermaid 源码", "Copied Mermaid source")
                        } label: {
                            Label(copied ? L("已复制源码", "Source Copied") : L("复制源码", "Copy Source"), systemImage: "doc.on.doc")
                        }

                        Button {
                            Task { await saveToPhotos() }
                        } label: {
                            Label(L("保存图片到相册", "Save to Photos"), systemImage: "square.and.arrow.down")
                        }
                        .disabled(isExporting)

                        if let exportURL {
                            ShareLink(item: exportURL) {
                                Label(L("分享图表图片", "Share Diagram Image"), systemImage: "square.and.arrow.up")
                            }
                        }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                            .font(.system(size: 15, weight: .medium))
                    }
                }
            }
        }
        .tint(LeverTheme.inkPrimary)
        .task {
            await prepareExportFile()
        }
        .onDisappear {
            if let exportURL {
                try? FileManager.default.removeItem(at: exportURL.deletingLastPathComponent())
            }
        }
        .alert(L("图表", "Diagram"), isPresented: Binding(get: { feedback != nil }, set: { if !$0 { feedback = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(feedback ?? "")
        }
    }

    private func prepareExportFile() async {
        guard exportURL == nil else { return }
        guard let png = await MermaidRenderEngine.shared.renderExportPNG(svg: svg, size: naturalSize, isDark: isDark) else { return }
        let fileTitle = title ?? "mermaid-diagram"
        exportURL = await Task.detached {
            let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
            try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
            let safe = fileTitle.replacingOccurrences(of: "/", with: "-")
            let url = dir.appendingPathComponent("\(safe.isEmpty ? "diagram" : safe).png")
            do {
                try png.write(to: url, options: [.atomic, .completeFileProtection])
                return url
            } catch {
                try? FileManager.default.removeItem(at: dir)
                return nil
            }
        }.value
    }

    private func saveToPhotos() async {
        isExporting = true
        defer { isExporting = false }
        if exportURL == nil {
            await prepareExportFile()
        }
        guard let url = exportURL else {
            feedback = L("无法导出图表图片", "Unable to export diagram image")
            return
        }
        do {
            try await PhotoLibrarySaver.save(fileURL: url)
            Haptics.success()
            feedback = L("已保存到相册", "Saved to Photos")
        } catch {
            feedback = error.localizedDescription
        }
    }
}

/// Interactive vector SVG zoomable WKWebView (razor-sharp at up to 10x pinch zoom + double-tap reset).
private struct MermaidVectorZoomWebView: UIViewRepresentable {
    let svg: String
    let naturalSize: CGSize
    let isDark: Bool

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.defaultWebpagePreferences.allowsContentJavaScript = false

        let wv = WKWebView(frame: .zero, configuration: config)
        wv.isOpaque = false
        wv.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) : .white
        wv.backgroundColor = bg
        wv.scrollView.backgroundColor = bg
        wv.scrollView.minimumZoomScale = 0.5
        wv.scrollView.maximumZoomScale = 10.0
        wv.scrollView.bouncesZoom = true
        wv.scrollView.showsHorizontalScrollIndicator = true
        wv.scrollView.showsVerticalScrollIndicator = true

        context.coordinator.lastKey = "\(isDark):\(svg.hashValue)"
        wv.loadHTMLString(Self.wrapSVG(svg: svg, naturalSize: naturalSize, isDark: isDark), baseURL: nil)
        return wv
    }

    func updateUIView(_ wv: WKWebView, context: Context) {
        let key = "\(isDark):\(svg.hashValue)"
        guard context.coordinator.lastKey != key else { return }
        context.coordinator.lastKey = key
        wv.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) : .white
        wv.backgroundColor = bg
        wv.scrollView.backgroundColor = bg
        wv.loadHTMLString(Self.wrapSVG(svg: svg, naturalSize: naturalSize, isDark: isDark), baseURL: nil)
    }

    final class Coordinator {
        var lastKey = ""
    }

    private static func wrapSVG(svg: String, naturalSize: CGSize, isDark: Bool) -> String {
        let bg = isDark ? "#141417" : "#ffffff"
        let b64 = Data(svg.utf8).base64EncodedString()
        // Render via <img src="data:image/svg+xml;base64,..."> to isolate diagram styles & disable links/scripts
        // while keeping native crisp vector scaling at any pinch zoom level in WebKit.
        let canvasW = max(320, Int(ceil(naturalSize.width)))
        let canvasH = max(240, Int(ceil(naturalSize.height)))
        return """
        <!doctype html>
        <html>
        <head>
        <meta charset="utf-8">
        <meta name="viewport" content="width=device-width, initial-scale=1.0, minimum-scale=0.5, maximum-scale=10.0, user-scalable=yes, viewport-fit=cover">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline';">
        <style>
          html, body {
            margin: 0;
            padding: 0;
            width: 100%;
            height: 100%;
            background: \(bg);
            display: flex;
            align-items: center;
            justify-content: center;
          }
          .wrap {
            padding: 20px;
            box-sizing: border-box;
            width: 100%;
            height: 100%;
            display: flex;
            align-items: center;
            justify-content: center;
          }
          img {
            max-width: 100%;
            max-height: 100%;
            width: auto;
            height: auto;
            object-fit: contain;
            user-select: none;
            -webkit-user-select: none;
          }
        </style>
        </head>
        <body>
          <div class="wrap">
            <img src="data:image/svg+xml;base64,\(b64)" width="\(canvasW)" height="\(canvasH)" alt="Mermaid Diagram" />
          </div>
        </body>
        </html>
        """
    }
}
