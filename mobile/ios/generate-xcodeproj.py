#!/usr/bin/env python3
"""Generate mobile/ios/Lever.xcodeproj cleanly from mobile/ios/Lever sources."""

import base64
import hashlib
import json
import os
import re
import shutil
import subprocess
import tempfile
from pathlib import Path

IOS_DIR = Path(__file__).resolve().parent
APP_DIR = IOS_DIR / "Lever"
PROJ_DIR = IOS_DIR / "Lever.xcodeproj"
SCHEMES_DIR = PROJ_DIR / "xcshareddata" / "xcschemes"


SPM_PACKAGES = [
    ("textual", "https://github.com/gonzalezreal/textual", "upToNextMinorVersion", "0.5.0", ["Textual"]),
    ("grdb", "https://github.com/groue/GRDB.swift.git", "upToNextMajorVersion", "7.12.0", ["GRDB"]),
    ("nuke", "https://github.com/kean/Nuke.git", "upToNextMajorVersion", "14.0.0", ["Nuke", "NukeUI"]),
    ("swiftterm", "https://github.com/migueldeicaza/SwiftTerm.git", "upToNextMajorVersion", "1.99.4", ["SwiftTerm"]),
]


def uid(seed: str) -> str:
    return hashlib.sha1(seed.encode("utf-8")).hexdigest()[:24].upper()


def resolve_marketing_version() -> str:
    raw = (os.environ.get("IOS_VERSION") or os.environ.get("VERSION") or "").strip()
    if not raw:
        pkg_json = IOS_DIR.parent.parent / "desktop" / "package.json"
        if pkg_json.exists():
            raw = str(json.loads(pkg_json.read_text(encoding="utf-8")).get("version", "")).strip()
    if not raw:
        raw = "0.7.0"
    version = raw.split("-", 1)[0].strip()
    if not re.fullmatch(r"\d+(?:\.\d+){0,2}", version):
        raise ValueError(f"invalid iOS MARKETING_VERSION: {raw!r}")
    return version


def resolve_build_number() -> str:
    build = os.environ.get("IOS_BUILD_NUMBER", "1").strip()
    if not re.fullmatch(r"\d+(?:\.\d+){0,2}", build) or len(build) > 18:
        raise ValueError(f"invalid iOS CURRENT_PROJECT_VERSION: {build!r}")
    return build


def copy_icon() -> None:
    src = IOS_DIR.parent / "icon.png"
    assets = APP_DIR / "Resources" / "Assets.xcassets"
    for asset in (
        "AppIcon.appiconset/AppIcon.png",
        "LeverPresetLogo.imageset/LeverPresetLogo.png",
    ):
        dst = assets / asset
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, dst)
    sync_desktop_provider_icons()
    sync_desktop_conversation_icons()
    sync_desktop_oauth_icons()


def write_vector_imageset(assets_dir: Path, name: str, svg_text: str, template: bool) -> None:
    img_dir = assets_dir / f"{name}.imageset"
    img_dir.mkdir(parents=True, exist_ok=True)
    svg_path = img_dir / f"{name}.svg"
    if not svg_path.exists() or svg_path.read_text(encoding="utf-8") != svg_text:
        svg_path.write_text(svg_text, encoding="utf-8")
    intent = "template" if template else "original"
    contents = (
        '{\n'
        '  "images": [\n'
        '    {\n'
        f'      "filename": "{name}.svg",\n'
        '      "idiom": "universal"\n'
        '    }\n'
        '  ],\n'
        '  "info": {\n'
        '    "author": "xcode",\n'
        '    "version": 1\n'
        '  },\n'
        '  "properties": {\n'
        '    "preserves-vector-representation": true,\n'
        f'    "template-rendering-intent": "{intent}"\n'
        '  }\n'
        '}\n'
    )
    (img_dir / "Contents.json").write_text(contents, encoding="utf-8")


def render_svg_transparent_png(svg_markup: str, out_png: Path, size: int = 180) -> bool:
    """Render complex filter-based SVG (e.g. antigravity.svg Gaussian blur mesh) via macOS WKWebView with true alpha transparency."""
    b64 = base64.b64encode(svg_markup.encode("utf-8")).decode("ascii")
    html = (
        '<!doctype html><html><head><style>'
        'html,body{margin:0;padding:0;background:transparent;overflow:hidden;width:100%;height:100%;}'
        f'img{{display:block;width:{size}px;height:{size}px;}}'
        '</style></head>'
        f'<body><img src="data:image/svg+xml;base64,{b64}"/></body></html>'
    )
    swift_script = f'''
import AppKit
import WebKit

final class Renderer: NSObject, WKNavigationDelegate {{
    let webView: WKWebView
    let outPath: String
    let size: Int

    init(outPath: String, size: Int) {{
        self.outPath = outPath
        self.size = size
        let cfg = WKWebViewConfiguration()
        self.webView = WKWebView(frame: NSRect(x: 0, y: 0, width: size, height: size), configuration: cfg)
        super.init()
        webView.navigationDelegate = self
        webView.setValue(false, forKey: "drawsBackground")
    }}

    func start(html: String) {{
        webView.loadHTMLString(html, baseURL: nil)
    }}

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {{
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.12) {{
            let snapCfg = WKSnapshotConfiguration()
            snapCfg.rect = CGRect(x: 0, y: 0, width: self.size, height: self.size)
            snapCfg.snapshotWidth = NSNumber(value: self.size)
            webView.takeSnapshot(with: snapCfg) {{ image, err in
                if let image,
                   let tiff = image.tiffRepresentation,
                   let rep = NSBitmapImageRep(data: tiff),
                   let png = rep.representation(using: .png, properties: [:]) {{
                    try? png.write(to: URL(fileURLWithPath: self.outPath))
                    exit(0)
                }} else {{
                    fputs("snapshot failed: \\(String(describing: err))\\n", stderr)
                    exit(1)
                }}
            }}
        }}
    }}
}}

let app = NSApplication.shared
app.setActivationPolicy(.prohibited)
let renderer = Renderer(outPath: CommandLine.arguments[2], size: {size})
let html = try String(contentsOfFile: CommandLine.arguments[1], encoding: .utf8)
renderer.start(html: html)
DispatchQueue.main.asyncAfter(deadline: .now() + 8.0) {{ exit(2) }}
app.run()
'''
    with tempfile.TemporaryDirectory() as tmp:
        html_path = Path(tmp) / "render.html"
        swift_path = Path(tmp) / "render.swift"
        html_path.write_text(html, encoding="utf-8")
        swift_path.write_text(swift_script, encoding="utf-8")
        res = subprocess.run(
            ["swift", str(swift_path), str(html_path), str(out_png)],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
            text=True,
            check=False,
        )
        return res.returncode == 0 and out_png.exists()


def sync_desktop_provider_icons() -> None:
    """Reuse Lever Desktop's exact RuntimeIcon.tsx SVG paths and antigravity.svg verbatim (zero hand-redrawing)."""
    repo_root = IOS_DIR.parent.parent
    runtime_tsx = repo_root / "web" / "src" / "components" / "RuntimeIcon.tsx"
    ag_svg = repo_root / "web" / "src" / "components" / "icons" / "antigravity.svg"
    assets_dir = APP_DIR / "Resources" / "Assets.xcassets"

    if runtime_tsx.exists():
        src = runtime_tsx.read_text(encoding="utf-8")

        def extract_entry(key: str) -> str:
            m = re.search(rf'\[\s*"{re.escape(key)}"\s*,(.*?)\],', src, re.S)
            if not m:
                return ""
            chunk = m.group(1).strip()
            # Normalize React JSX SVG attributes to standard XML SVG attributes
            chunk = chunk.replace("<>", "").replace("</>", "")
            chunk = chunk.replace("fillRule=", "fill-rule=").replace("clipRule=", "clip-rule=")
            return chunk.rstrip(",").strip()

        specs = [
            ("ProviderCodex", "codex", True),
            ("ProviderClaude", "claude", False),
            ("ProviderPi", "pi", True),
            ("ProviderDsh", "dsh", True),
        ]
        for asset_name, key, is_template in specs:
            inner = extract_entry(key)
            if not inner:
                continue
            fill_attr = ' fill="#000000"' if is_template else ""
            svg = (
                f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"{fill_attr}>\n'
                f'  {inner}\n'
                '</svg>\n'
            )
            write_vector_imageset(assets_dir, asset_name, svg, template=is_template)

    # Exact Antigravity press SVG asset framed identically to Desktop RuntimeIcon.tsx (x=-3 y=-3 width=30 height=30 on 24x24 == viewBox 18 18 144 144 on 180x180)
    if ag_svg.exists():
        ag_dir = assets_dir / "ProviderAntigravity.imageset"
        ag_png = ag_dir / "ProviderAntigravity.png"
        ag_dir.mkdir(parents=True, exist_ok=True)
        needs_render = not ag_png.exists() or ag_svg.stat().st_mtime > ag_png.stat().st_mtime
        if needs_render:
            raw_svg = ag_svg.read_text(encoding="utf-8")
            # Render the SVG inline at full 360px Retina resolution (no intermediate 24px rasterization)
            framed_svg = raw_svg.replace('viewBox="0 0 180 180"', 'viewBox="18 18 144 144"', 1)
            render_svg_transparent_png(framed_svg, ag_png, size=180)
        (ag_dir / "Contents.json").write_text(
            '{\n'
            '  "images": [\n'
            '    {\n'
            '      "filename": "ProviderAntigravity.png",\n'
            '      "idiom": "universal"\n'
            '    }\n'
            '  ],\n'
            '  "info": {\n'
            '    "author": "xcode",\n'
            '    "version": 1\n'
            '  }\n'
            '}\n',
            encoding="utf-8",
        )


def _normalize_svg_path(d: str) -> str:
    """Expand compact SVG arc flags (e.g. `011.412` -> `0 1 1.412`) for strict Apple CoreSVG parsing."""
    num_re = re.compile(r"[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?")
    out: list[str] = []
    i = 0
    n = len(d)
    cmd = ""
    while i < n:
        while i < n and (d[i].isspace() or d[i] == ","):
            i += 1
        if i >= n:
            break
        if d[i].isalpha():
            cmd = d[i]
            out.append(cmd)
            i += 1
            continue
        if cmd in ("a", "A"):
            params: list[str] = []
            for p_idx in range(7):
                while i < n and (d[i].isspace() or d[i] == ","):
                    i += 1
                if p_idx in (3, 4):
                    params.append(d[i])
                    i += 1
                else:
                    m = num_re.match(d, i)
                    if not m:
                        return d
                    params.append(m.group(0))
                    i = m.end()
            out.append(" ".join(params))
        else:
            m = num_re.match(d, i)
            if not m:
                return d
            out.append(m.group(0))
            i = m.end()
    return " ".join(out)


def sync_desktop_conversation_icons() -> None:
    """Sync Desktop's exact Lucide circular conversation icons (MessagesCircle / MessageCircle / MessageCirclePlus)."""
    repo_root = IOS_DIR.parent.parent
    lucide_dir = repo_root / "web" / "node_modules" / "lucide-react" / "dist" / "esm" / "icons"
    assets_dir = APP_DIR / "Resources" / "Assets.xcassets"

    fallbacks: dict[str, list[str]] = {
        "messages-circle": [
            "M19.95 10.05a7 7 0 011.412 7.872 1 1 0 00-.058.787l.675 2.089a1 1 0 01-1.236 1.168l-2.155-.631a1 1 0 00-.745.06 7 7 0 01-7.793-1.445",
            "M2.696 12.708a1 1 0 00-.058-.785 7 7 0 113.518 3.473 1 1 0 00-.744-.061l-2.155.63a1 1 0 01-1.236-1.167z",
        ],
        "message-circle": [
            "M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413-.998a2 2 0 0 1 1.099.092 10 10 0 1 0-4.777-4.719",
        ],
        "message-circle-plus": [
            "M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413-.998a2 2 0 0 1 1.099.092 10 10 0 1 0-4.777-4.719",
            "M8 12h8",
            "M12 8v8",
        ],
    }

    def load_paths(icon_name: str) -> list[str]:
        mjs = lucide_dir / f"{icon_name}.mjs"
        if mjs.exists():
            found = re.findall(r'\bd:\s*"([^"]+)"', mjs.read_text(encoding="utf-8"))
            if found:
                return [_normalize_svg_path(p) for p in found]
        return [_normalize_svg_path(p) for p in fallbacks[icon_name]]

    def make_stroke_svg(paths: list[str], stroke_width: str = "2") -> str:
        body = "\n".join(f'  <path d="{d}"/>' for d in paths)
        return (
            '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="18" height="18" '
            f'fill="none" stroke="#000000" stroke-width="{stroke_width}" '
            'stroke-linecap="round" stroke-linejoin="round">\n'
            f'{body}\n'
            '</svg>\n'
        )

    topic_paths = load_paths("messages-circle")
    chat_paths = load_paths("message-circle")
    chat_plus_paths = load_paths("message-circle-plus")

    write_vector_imageset(assets_dir, "IconTopic", make_stroke_svg(topic_paths), template=True)
    write_vector_imageset(assets_dir, "IconChat", make_stroke_svg(chat_paths), template=True)
    write_vector_imageset(assets_dir, "IconChatPlus", make_stroke_svg(chat_plus_paths), template=True)

    filled_d = chat_paths[0]
    if not filled_d.lower().endswith("z"):
        filled_d = f"{filled_d} z"
    filled_svg = (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="18" height="18" '
        'fill="#000000" stroke="#000000" stroke-width="1.5" '
        'stroke-linecap="round" stroke-linejoin="round">\n'
        f'  <path d="{filled_d}"/>\n'
        '</svg>\n'
    )
    write_vector_imageset(assets_dir, "IconChatFilled", filled_svg, template=True)


def sync_desktop_oauth_icons() -> None:
    """Reuse Lever Web's exact official Apple / Google (4-color) / GitHub SVG marks from OAuthProviderButtons.tsx."""
    repo_root = IOS_DIR.parent.parent
    oauth_tsx = repo_root / "web" / "src" / "cloud" / "OAuthProviderButtons.tsx"
    assets_dir = APP_DIR / "Resources" / "Assets.xcassets"
    if not oauth_tsx.exists():
        return
    src = oauth_tsx.read_text(encoding="utf-8")

    def extract_svg_inner(provider: str) -> str:
        m = re.search(
            rf'case\s+"{re.escape(provider)}"\s*:\s*return\s*\(\s*<svg[^>]*>(.*?)</svg>\s*\)\s*;',
            src,
            re.S,
        )
        if not m:
            return ""
        inner = m.group(1).strip()
        inner = inner.replace("fillRule=", "fill-rule=").replace("clipRule=", "clip-rule=")
        inner = re.sub(
            r'd="([^"]+)"',
            lambda dm: f'd="{_normalize_svg_path(dm.group(1))}"',
            inner,
        )
        return inner

    specs = [
        ("OAuthApple", "apple", True),
        ("OAuthGoogle", "google", False),
        ("OAuthGitHub", "github", True),
    ]
    for asset_name, provider_key, is_template in specs:
        inner = extract_svg_inner(provider_key)
        if not inner:
            continue
        fill_attr = ' fill="#000000"' if is_template else ""
        svg = (
            f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"{fill_attr}>\n'
            f'  {inner}\n'
            '</svg>\n'
        )
        write_vector_imageset(assets_dir, asset_name, svg, template=is_template)


def sync_mermaid_bundle() -> bool:
    """Copy Lever Web's exact Mermaid bundle into iOS app resources for offline diagram rendering."""
    repo_root = IOS_DIR.parent.parent
    src = repo_root / "web" / "node_modules" / "mermaid" / "dist" / "mermaid.min.js"
    dst = APP_DIR / "Resources" / "Vendor" / "mermaid.min.js"
    if src.exists():
        dst.parent.mkdir(parents=True, exist_ok=True)
        if not dst.exists() or src.stat().st_size != dst.stat().st_size or src.stat().st_mtime > dst.stat().st_mtime:
            shutil.copy2(src, dst)
    return dst.exists()


def generate() -> None:
    marketing_version = resolve_marketing_version()
    build_number = resolve_build_number()
    copy_icon()
    has_mermaid = sync_mermaid_bundle()
    has_privacy_manifest = (APP_DIR / "Resources" / "PrivacyInfo.xcprivacy").exists()
    swift_files = sorted(p.relative_to(IOS_DIR).as_posix() for p in APP_DIR.rglob("*.swift"))

    # Stable deterministic object IDs
    ID_PROJECT = uid("project")
    ID_MAIN_GROUP = uid("group:main")
    ID_SOURCES_GROUP = uid("group:Lever")
    ID_FRAMEWORKS_GROUP = uid("group:Frameworks")
    ID_PRODUCTS_GROUP = uid("group:Products")
    ID_PRODUCT_APP = uid("product:Lever.app")
    ID_TARGET = uid("target:Lever")
    ID_SOURCES_PHASE = uid("phase:Sources")
    ID_FRAMEWORKS_PHASE = uid("phase:Frameworks")
    ID_RESOURCES_PHASE = uid("phase:Resources")
    ID_PROJ_CONFIG_LIST = uid("configlist:project")
    ID_TARGET_CONFIG_LIST = uid("configlist:target")
    ID_PROJ_DEBUG = uid("config:project:Debug")
    ID_PROJ_RELEASE = uid("config:project:Release")
    ID_TARGET_DEBUG = uid("config:target:Debug")
    ID_TARGET_RELEASE = uid("config:target:Release")

    ID_XCFRAMEWORK_REF = uid("fileref:LeverCore.xcframework")
    ID_XCFRAMEWORK_BUILD = uid("buildfile:LeverCore.xcframework")
    ID_ASSETS_REF = uid("fileref:Assets.xcassets")
    ID_ASSETS_BUILD = uid("buildfile:Assets.xcassets")
    ID_MERMAID_REF = uid("fileref:mermaid.min.js")
    ID_MERMAID_BUILD = uid("buildfile:mermaid.min.js")
    ID_INFO_PLIST_REF = uid("fileref:Info.plist")
    ID_ENTITLEMENTS_REF = uid("fileref:Lever.entitlements")
    ID_PRIVACY_REF = uid("fileref:PrivacyInfo.xcprivacy")
    ID_PRIVACY_BUILD = uid("buildfile:PrivacyInfo.xcprivacy")
    ID_LIBRESOLV_REF = uid("fileref:libresolv.tbd")
    ID_LIBRESOLV_BUILD = uid("buildfile:libresolv.tbd")
    build_files = [
        f"\t\t{ID_XCFRAMEWORK_BUILD} /* LeverCore.xcframework in Frameworks */ = {{isa = PBXBuildFile; fileRef = {ID_XCFRAMEWORK_REF} /* LeverCore.xcframework */; }};",
        f"\t\t{ID_LIBRESOLV_BUILD} /* libresolv.tbd in Frameworks */ = {{isa = PBXBuildFile; fileRef = {ID_LIBRESOLV_REF} /* libresolv.tbd */; }};",
        f"\t\t{ID_ASSETS_BUILD} /* Assets.xcassets in Resources */ = {{isa = PBXBuildFile; fileRef = {ID_ASSETS_REF} /* Assets.xcassets */; }};",
    ]
    file_refs = [
        f"\t\t{ID_PRODUCT_APP} /* Lever.app */ = {{isa = PBXFileReference; explicitFileType = wrapper.application; includeInIndex = 0; path = Lever.app; sourceTree = BUILT_PRODUCTS_DIR; }};",
        f"\t\t{ID_XCFRAMEWORK_REF} /* LeverCore.xcframework */ = {{isa = PBXFileReference; lastKnownFileType = wrapper.xcframework; name = LeverCore.xcframework; path = Frameworks/LeverCore.xcframework; sourceTree = \"<group>\"; }};",
        f"\t\t{ID_LIBRESOLV_REF} /* libresolv.tbd */ = {{isa = PBXFileReference; lastKnownFileType = \"sourcecode.text-based-dylib-definition\"; name = libresolv.tbd; path = usr/lib/libresolv.tbd; sourceTree = SDKROOT; }};",
        f"\t\t{ID_ASSETS_REF} /* Assets.xcassets */ = {{isa = PBXFileReference; lastKnownFileType = folder.assetcatalog; path = Lever/Resources/Assets.xcassets; sourceTree = \"<group>\"; }};",
        f"\t\t{ID_INFO_PLIST_REF} /* Info.plist */ = {{isa = PBXFileReference; lastKnownFileType = text.plist.xml; path = Lever/Resources/Info.plist; sourceTree = \"<group>\"; }};",
        f"\t\t{ID_ENTITLEMENTS_REF} /* Lever.entitlements */ = {{isa = PBXFileReference; lastKnownFileType = text.plist.entitlements; path = Lever/Resources/Lever.entitlements; sourceTree = \"<group>\"; }};",
    ]
    source_build_entries = []
    resource_build_entries = [
        f"\t\t\t\t{ID_ASSETS_BUILD} /* Assets.xcassets in Resources */,",
    ]
    source_group_children = [
        f"\t\t\t\t{ID_ASSETS_REF} /* Assets.xcassets */,",
        f"\t\t\t\t{ID_INFO_PLIST_REF} /* Info.plist */,",
        f"\t\t\t\t{ID_ENTITLEMENTS_REF} /* Lever.entitlements */,",
    ]
    if has_privacy_manifest:
        file_refs.append(
            f"\t\t{ID_PRIVACY_REF} /* PrivacyInfo.xcprivacy */ = {{isa = PBXFileReference; lastKnownFileType = text.xml; name = PrivacyInfo.xcprivacy; path = Lever/Resources/PrivacyInfo.xcprivacy; sourceTree = \"<group>\"; }};"
        )
        build_files.append(
            f"\t\t{ID_PRIVACY_BUILD} /* PrivacyInfo.xcprivacy in Resources */ = {{isa = PBXBuildFile; fileRef = {ID_PRIVACY_REF} /* PrivacyInfo.xcprivacy */; }};"
        )
        resource_build_entries.append(
            f"\t\t\t\t{ID_PRIVACY_BUILD} /* PrivacyInfo.xcprivacy in Resources */,"
        )
        source_group_children.append(
            f"\t\t\t\t{ID_PRIVACY_REF} /* PrivacyInfo.xcprivacy */,"
        )
    if has_mermaid:
        file_refs.append(
            f"\t\t{ID_MERMAID_REF} /* mermaid.min.js */ = {{isa = PBXFileReference; lastKnownFileType = sourcecode.javascript; name = mermaid.min.js; path = Lever/Resources/Vendor/mermaid.min.js; sourceTree = \"<group>\"; }};"
        )
        build_files.append(
            f"\t\t{ID_MERMAID_BUILD} /* mermaid.min.js in Resources */ = {{isa = PBXBuildFile; fileRef = {ID_MERMAID_REF} /* mermaid.min.js */; }};"
        )
        resource_build_entries.append(
            f"\t\t\t\t{ID_MERMAID_BUILD} /* mermaid.min.js in Resources */,"
        )
        source_group_children.append(
            f"\t\t\t\t{ID_MERMAID_REF} /* mermaid.min.js */,"
        )

    # Localized InfoPlist.strings (en + zh-Hans) as a PBXVariantGroup so iOS
    # permission prompts and system controls match the device language.
    variant_groups: list[str] = []
    infoplist_lprojs = [
        lang
        for lang in ("en", "zh-Hans")
        if (APP_DIR / "Resources" / f"{lang}.lproj" / "InfoPlist.strings").exists()
    ]
    if infoplist_lprojs:
        vg_id = uid("variantgroup:InfoPlist.strings")
        vg_build = uid("buildfile:InfoPlist.strings")
        vg_children = []
        for lang in infoplist_lprojs:
            ref_id = uid(f"fileref:{lang}.lproj/InfoPlist.strings")
            file_refs.append(
                f'\t\t{ref_id} /* {lang} */ = {{isa = PBXFileReference; lastKnownFileType = text.plist.strings; name = "{lang}"; path = "Lever/Resources/{lang}.lproj/InfoPlist.strings"; sourceTree = "<group>"; }};'
            )
            vg_children.append(f"\t\t\t\t{ref_id} /* {lang} */,")
        variant_groups.append(
            f'\t\t{vg_id} /* InfoPlist.strings */ = {{\n'
            f'\t\t\tisa = PBXVariantGroup;\n'
            f'\t\t\tchildren = (\n'
            f'{chr(10).join(vg_children)}\n'
            f'\t\t\t);\n'
            f'\t\t\tname = InfoPlist.strings;\n'
            f'\t\t\tsourceTree = "<group>";\n'
            f'\t\t}};'
        )
        build_files.append(
            f"\t\t{vg_build} /* InfoPlist.strings in Resources */ = {{isa = PBXBuildFile; fileRef = {vg_id} /* InfoPlist.strings */; }};"
        )
        resource_build_entries.append(
            f"\t\t\t\t{vg_build} /* InfoPlist.strings in Resources */,"
        )
        source_group_children.append(
            f"\t\t\t\t{vg_id} /* InfoPlist.strings */,"
        )

    desktop_ref, desktop_build = uid("fileref:Desktop"), uid("buildfile:Desktop")
    file_refs.append(f'\t\t{desktop_ref} /* Desktop */ = {{isa = PBXFileReference; lastKnownFileType = folder; name = Desktop; path = Lever/Resources/Desktop; sourceTree = "<group>"; }};')
    build_files.append(f"\t\t{desktop_build} /* Desktop in Resources */ = {{isa = PBXBuildFile; fileRef = {desktop_ref} /* Desktop */; }};")
    resource_build_entries.append(f"\t\t\t\t{desktop_build} /* Desktop in Resources */,")
    source_group_children.append(f"\t\t\t\t{desktop_ref} /* Desktop */,")

    # The note editor is built from Lever Web (`vite build --mode mobile-note`)
    # and loaded from the bundle as a folder, keeping its relative paths.
    if (APP_DIR / "Resources" / "NoteEditor" / "mobile-note.html").exists():
        note_ref, note_build = uid("fileref:NoteEditor"), uid("buildfile:NoteEditor")
        file_refs.append(f"\t\t{note_ref} /* NoteEditor */ = {{isa = PBXFileReference; lastKnownFileType = folder; name = NoteEditor; path = Lever/Resources/NoteEditor; sourceTree = \"<group>\"; }};")
        build_files.append(f"\t\t{note_build} /* NoteEditor in Resources */ = {{isa = PBXBuildFile; fileRef = {note_ref} /* NoteEditor */; }};")
        resource_build_entries.append(f"\t\t\t\t{note_build} /* NoteEditor in Resources */,")
        source_group_children.append(f"\t\t\t\t{note_ref} /* NoteEditor */,")

    package_refs, product_refs, package_objects, product_objects, product_builds = [], [], [], [], []
    for key, url, rule, version, products in SPM_PACKAGES:
        pkg = uid(f"pkg:{key}")
        package_refs.append(pkg)
        package_objects.append(f'		{pkg} = {{isa = XCRemoteSwiftPackageReference; repositoryURL = "{url}"; requirement = {{kind = {rule}; minimumVersion = {version}; }}; }};')
        for name in products:
            product, build = uid(f"pkgprod:{name}"), uid(f"buildfile:{name}")
            product_refs.append(product)
            product_builds.append(build)
            product_objects.append(f"		{product} = {{isa = XCSwiftPackageProductDependency; package = {pkg}; productName = {name}; }};")
            build_files.append(f"		{build} /* {name} */ = {{isa = PBXBuildFile; productRef = {product}; }};")

    widget = uid("target:widget")
    widget_product = uid("product:widget")
    widget_sources = uid("phase:widget-sources")
    widget_resources = uid("phase:widget-resources")
    widget_configs = uid("configlist:widget")
    widget_dependency = uid("dependency:widget")
    widget_proxy = uid("proxy:widget")
    nse = uid("target:nse")
    nse_product = uid("product:nse")
    nse_sources = uid("phase:nse-sources")
    nse_resources = uid("phase:nse-resources")
    nse_configs = uid("configlist:nse")
    nse_dependency = uid("dependency:nse")
    nse_proxy = uid("proxy:nse")
    share = uid("target:share")
    share_product = uid("product:share")
    share_sources = uid("phase:share-sources")
    share_resources = uid("phase:share-resources")
    share_configs = uid("configlist:share")
    share_dependency = uid("dependency:share")
    share_proxy = uid("proxy:share")
    embed_phase, embed_build = uid("phase:embed"), uid("buildfile:embed")
    embed_nse_build = uid("buildfile:embed-nse")
    embed_share_build = uid("buildfile:embed-share")
    widget_entries = []
    nse_entries = []
    share_entries = []
    widget_resource_entries = []
    nse_resource_entries = []
    share_resource_entries = []
    if has_privacy_manifest:
        for ext_name, ext_res in (
            ("widget", widget_resource_entries),
            ("nse", nse_resource_entries),
            ("share", share_resource_entries),
        ):
            ext_priv_build = uid(f"{ext_name}-build:PrivacyInfo.xcprivacy")
            build_files.append(
                f"\t\t{ext_priv_build} /* PrivacyInfo.xcprivacy in Resources */ = {{isa = PBXBuildFile; fileRef = {ID_PRIVACY_REF} /* PrivacyInfo.xcprivacy */; }};"
            )
            ext_res.append(ext_priv_build)
    widget_dir = IOS_DIR / "LeverLiveActivity"
    nse_dir = IOS_DIR / "LeverNotificationService"
    share_dir = IOS_DIR / "LeverShareExtension"
    shared = IOS_DIR / "Shared"
    swift_files += sorted(p.relative_to(IOS_DIR).as_posix() for root in (shared, widget_dir, nse_dir, share_dir) for p in root.glob("*.swift"))
    file_refs.append(f'		{widget_product} = {{isa = PBXFileReference; explicitFileType = "wrapper.app-extension"; path = LeverLiveActivityExtension.appex; sourceTree = BUILT_PRODUCTS_DIR; }};')
    file_refs.append(f'		{nse_product} = {{isa = PBXFileReference; explicitFileType = "wrapper.app-extension"; path = LeverNotificationServiceExtension.appex; sourceTree = BUILT_PRODUCTS_DIR; }};')
    file_refs.append(f'		{share_product} = {{isa = PBXFileReference; explicitFileType = "wrapper.app-extension"; path = LeverShareExtension.appex; sourceTree = BUILT_PRODUCTS_DIR; }};')
    build_files.append(f'		{embed_build} = {{isa = PBXBuildFile; fileRef = {widget_product}; settings = {{ATTRIBUTES = (RemoveHeadersOnCopy, ); }}; }};')
    build_files.append(f'		{embed_nse_build} = {{isa = PBXBuildFile; fileRef = {nse_product}; settings = {{ATTRIBUTES = (RemoveHeadersOnCopy, ); }}; }};')
    build_files.append(f'		{embed_share_build} = {{isa = PBXBuildFile; fileRef = {share_product}; settings = {{ATTRIBUTES = (RemoveHeadersOnCopy, ); }}; }};')

    for rel in swift_files:
        name = Path(rel).name
        f_id = uid(f"fileref:{rel}")
        b_id = uid(f"buildfile:{rel}")
        file_refs.append(
            f"\t\t{f_id} /* {name} */ = {{isa = PBXFileReference; lastKnownFileType = sourcecode.swift; name = \"{name}\"; path = \"{rel}\"; sourceTree = \"<group>\"; }};"
        )
        build_files.append(
            f"\t\t{b_id} /* {name} in Sources */ = {{isa = PBXBuildFile; fileRef = {f_id} /* {name} */; }};"
        )
        if rel.startswith("LeverLiveActivity/") or rel in ("Shared/LeverActivityAttributes.swift", "Shared/AppLocalization.swift"):
            widget_build = uid(f"widget-build:{rel}")
            build_files.append(f"		{widget_build} = {{isa = PBXBuildFile; fileRef = {f_id}; }};")
            widget_entries.append(widget_build)
        if rel.startswith("LeverNotificationService/") or rel in ("Shared/LeverPushCrypto.swift", "Shared/LeverPushPrefetch.swift", "Shared/AppLocalization.swift"):
            nse_build = uid(f"nse-build:{rel}")
            build_files.append(f"		{nse_build} = {{isa = PBXBuildFile; fileRef = {f_id}; }};")
            nse_entries.append(nse_build)
        if rel.startswith("LeverShareExtension/") or rel in ("Shared/LeverSharedInbox.swift", "Shared/AppLocalization.swift"):
            share_build = uid(f"share-build:{rel}")
            build_files.append(f"		{share_build} = {{isa = PBXBuildFile; fileRef = {f_id}; }};")
            share_entries.append(share_build)
        if not rel.startswith(("LeverLiveActivity/", "LeverNotificationService/", "LeverShareExtension/")):
            source_build_entries.append(f"\t\t\t\t{b_id} /* {name} in Sources */,")
        source_group_children.append(f"\t\t\t\t{f_id} /* {name} */,")

    common_target_settings = f"""
				ASSETCATALOG_COMPILER_APPICON_NAME = AppIcon;
				CODE_SIGN_ENTITLEMENTS = Lever/Resources/Lever.entitlements;
				CODE_SIGN_STYLE = Automatic;
				CURRENT_PROJECT_VERSION = {build_number};
				DEVELOPMENT_TEAM = "";
				ENABLE_PREVIEWS = YES;
				"EXCLUDED_ARCHS[sdk=iphonesimulator*]" = x86_64;
				FRAMEWORK_SEARCH_PATHS = (
					"$(inherited)",
					"$(PROJECT_DIR)/Frameworks",
				);
				GENERATE_INFOPLIST_FILE = NO;
				INFOPLIST_FILE = Lever/Resources/Info.plist;
				IPHONEOS_DEPLOYMENT_TARGET = 18.0;
				LD_RUNPATH_SEARCH_PATHS = (
					"$(inherited)",
					"@executable_path/Frameworks",
				);
				MARKETING_VERSION = {marketing_version};
				OTHER_LDFLAGS = (
					"$(inherited)",
					"-framework",
					"Security",
					"-framework",
					"Network",
					"-framework",
					"UserNotifications",
					"-framework",
					"AVFoundation",
					"-framework",
					"CFNetwork",
					"-framework",
					"SystemConfiguration",
				);
				PRODUCT_BUNDLE_IDENTIFIER = app.lever.mobile;
				PRODUCT_NAME = Lever;
				SDKROOT = iphoneos;
				SUPPORTED_PLATFORMS = "iphoneos iphonesimulator";
				SUPPORTS_MACCATALYST = NO;
				SWIFT_EMIT_LOC_STRINGS = NO;
				SWIFT_VERSION = 5.0;
				TARGETED_DEVICE_FAMILY = "1,2";
"""

    widget_settings = f"""
        APPLICATION_EXTENSION_API_ONLY = YES;
        CODE_SIGN_STYLE = Automatic;
        CURRENT_PROJECT_VERSION = {build_number};
        DEVELOPMENT_TEAM = "";
        IPHONEOS_DEPLOYMENT_TARGET = 18.0;
        MARKETING_VERSION = {marketing_version};
        INFOPLIST_FILE = LeverLiveActivity/Info.plist;
        PRODUCT_BUNDLE_IDENTIFIER = "app.lever.mobile.live-activity";
        PRODUCT_NAME = LeverLiveActivityExtension;
        SKIP_INSTALL = YES;
        SWIFT_VERSION = 5.0;
        TARGETED_DEVICE_FAMILY = "1,2";
    """
    widget_config_ids = [uid(f"widget-config:{name}") for name in ("Debug", "Release")]
    widget_config_objects = [
        f"{config} = {{isa = XCBuildConfiguration; buildSettings = {{{widget_settings}}}; name = {name}; }};"
        for name, config in zip(("Debug", "Release"), widget_config_ids)
    ]

    nse_settings = f"""
        APPLICATION_EXTENSION_API_ONLY = YES;
        CODE_SIGN_ENTITLEMENTS = LeverNotificationService/LeverNotificationService.entitlements;
        CODE_SIGN_STYLE = Automatic;
        CURRENT_PROJECT_VERSION = {build_number};
        DEVELOPMENT_TEAM = "";
        IPHONEOS_DEPLOYMENT_TARGET = 18.0;
        MARKETING_VERSION = {marketing_version};
        INFOPLIST_FILE = LeverNotificationService/Info.plist;
        PRODUCT_BUNDLE_IDENTIFIER = "app.lever.mobile.notification-service";
        PRODUCT_NAME = LeverNotificationServiceExtension;
        SKIP_INSTALL = YES;
        SWIFT_VERSION = 5.0;
        TARGETED_DEVICE_FAMILY = "1,2";
    """
    nse_config_ids = [uid(f"nse-config:{name}") for name in ("Debug", "Release")]
    nse_config_objects = [
        f"{config} = {{isa = XCBuildConfiguration; buildSettings = {{{nse_settings}}}; name = {name}; }};"
        for name, config in zip(("Debug", "Release"), nse_config_ids)
    ]

    share_settings = f"""
        APPLICATION_EXTENSION_API_ONLY = YES;
        CODE_SIGN_ENTITLEMENTS = LeverShareExtension/LeverShareExtension.entitlements;
        CODE_SIGN_STYLE = Automatic;
        CURRENT_PROJECT_VERSION = {build_number};
        DEVELOPMENT_TEAM = "";
        IPHONEOS_DEPLOYMENT_TARGET = 18.0;
        MARKETING_VERSION = {marketing_version};
        INFOPLIST_FILE = LeverShareExtension/Info.plist;
        PRODUCT_BUNDLE_IDENTIFIER = "app.lever.mobile.share";
        PRODUCT_NAME = LeverShareExtension;
        SKIP_INSTALL = YES;
        SWIFT_VERSION = 5.0;
        TARGETED_DEVICE_FAMILY = "1,2";
    """
    share_config_ids = [uid(f"share-config:{name}") for name in ("Debug", "Release")]
    share_config_objects = [
        f"{config} = {{isa = XCBuildConfiguration; buildSettings = {{{share_settings}}}; name = {name}; }};"
        for name, config in zip(("Debug", "Release"), share_config_ids)
    ]

    pbxproj = f"""// !$*UTF8*$!
{{
	archiveVersion = 1;
	classes = {{
	}};
	objectVersion = 56;
	objects = {{

        {widget} /* LeverLiveActivityExtension */ = {{
            isa = PBXNativeTarget; buildConfigurationList = {widget_configs};
            buildPhases = ({widget_sources}, {widget_resources}, ); buildRules = (); dependencies = ();
            name = LeverLiveActivityExtension; productReference = {widget_product};
            productType = "com.apple.product-type.app-extension";
        }};
        {widget_configs} = {{isa = XCConfigurationList; buildConfigurations = ({', '.join(widget_config_ids)}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};
        {chr(10).join(widget_config_objects)}
        {widget_sources} = {{isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(widget_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {widget_resources} = {{isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(widget_resource_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {widget_proxy} = {{isa = PBXContainerItemProxy; containerPortal = {ID_PROJECT}; proxyType = 1; remoteGlobalIDString = {widget}; remoteInfo = LeverLiveActivityExtension; }};
        {widget_dependency} = {{isa = PBXTargetDependency; target = {widget}; targetProxy = {widget_proxy}; }};
        {nse} /* LeverNotificationServiceExtension */ = {{
            isa = PBXNativeTarget; buildConfigurationList = {nse_configs};
            buildPhases = ({nse_sources}, {nse_resources}, ); buildRules = (); dependencies = ();
            name = LeverNotificationServiceExtension; productReference = {nse_product};
            productType = "com.apple.product-type.app-extension";
        }};
        {nse_configs} = {{isa = XCConfigurationList; buildConfigurations = ({', '.join(nse_config_ids)}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};
        {chr(10).join(nse_config_objects)}
        {nse_sources} = {{isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(nse_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {nse_resources} = {{isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(nse_resource_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {nse_proxy} = {{isa = PBXContainerItemProxy; containerPortal = {ID_PROJECT}; proxyType = 1; remoteGlobalIDString = {nse}; remoteInfo = LeverNotificationServiceExtension; }};
        {nse_dependency} = {{isa = PBXTargetDependency; target = {nse}; targetProxy = {nse_proxy}; }};
        {share} /* LeverShareExtension */ = {{
            isa = PBXNativeTarget; buildConfigurationList = {share_configs};
            buildPhases = ({share_sources}, {share_resources}, ); buildRules = (); dependencies = ();
            name = LeverShareExtension; productReference = {share_product};
            productType = "com.apple.product-type.app-extension";
        }};
        {share_configs} = {{isa = XCConfigurationList; buildConfigurations = ({', '.join(share_config_ids)}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};
        {chr(10).join(share_config_objects)}
        {share_sources} = {{isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(share_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {share_resources} = {{isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ({', '.join(share_resource_entries)}); runOnlyForDeploymentPostprocessing = 0; }};
        {share_proxy} = {{isa = PBXContainerItemProxy; containerPortal = {ID_PROJECT}; proxyType = 1; remoteGlobalIDString = {share}; remoteInfo = LeverShareExtension; }};
        {share_dependency} = {{isa = PBXTargetDependency; target = {share}; targetProxy = {share_proxy}; }};
        {embed_phase} = {{isa = PBXCopyFilesBuildPhase; buildActionMask = 2147483647; dstPath = ""; dstSubfolderSpec = 13; files = ({embed_build}, {embed_nse_build}, {embed_share_build}, ); name = "Embed App Extensions"; runOnlyForDeploymentPostprocessing = 0; }};

/* Begin PBXBuildFile section */
{chr(10).join(build_files)}
/* End PBXBuildFile section */

/* Begin PBXFileReference section */
{chr(10).join(file_refs)}
/* End PBXFileReference section */

/* Begin PBXFrameworksBuildPhase section */
		{ID_FRAMEWORKS_PHASE} /* Frameworks */ = {{
			isa = PBXFrameworksBuildPhase;
			buildActionMask = 2147483647;
			files = (
				{ID_XCFRAMEWORK_BUILD} /* LeverCore.xcframework in Frameworks */,
				{ID_LIBRESOLV_BUILD} /* libresolv.tbd in Frameworks */,
				{', '.join(product_builds)},
			);
			runOnlyForDeploymentPostprocessing = 0;
		}};
/* End PBXFrameworksBuildPhase section */

/* Begin PBXGroup section */
		{ID_MAIN_GROUP} = {{
			isa = PBXGroup;
			children = (
				{ID_SOURCES_GROUP} /* Lever */,
				{ID_FRAMEWORKS_GROUP} /* Frameworks */,
				{ID_PRODUCTS_GROUP} /* Products */,
			);
			sourceTree = "<group>";
		}};
		{ID_SOURCES_GROUP} /* Lever */ = {{
			isa = PBXGroup;
			children = (
{chr(10).join(source_group_children)}
			);
			name = Lever;
			sourceTree = "<group>";
		}};
		{ID_FRAMEWORKS_GROUP} /* Frameworks */ = {{
			isa = PBXGroup;
			children = (
				{ID_XCFRAMEWORK_REF} /* LeverCore.xcframework */,
				{ID_LIBRESOLV_REF} /* libresolv.tbd */,
			);
			name = Frameworks;
			sourceTree = "<group>";
		}};
		{ID_PRODUCTS_GROUP} /* Products */ = {{
			isa = PBXGroup;
			children = (
				{ID_PRODUCT_APP} /* Lever.app */,
                {widget_product},
                {nse_product},
                {share_product},
			);
			name = Products;
			sourceTree = "<group>";
		}};
/* End PBXGroup section */

/* Begin PBXNativeTarget section */
		{ID_TARGET} /* Lever */ = {{
			isa = PBXNativeTarget;
			buildConfigurationList = {ID_TARGET_CONFIG_LIST} /* Build configuration list for PBXNativeTarget "Lever" */;
			buildPhases = (
				{ID_SOURCES_PHASE} /* Sources */,
				{ID_FRAMEWORKS_PHASE} /* Frameworks */,
				{ID_RESOURCES_PHASE} /* Resources */,
                {embed_phase},
			);
			buildRules = (
			);
			dependencies = (
                {widget_dependency},
                {nse_dependency},
                {share_dependency},
			);
			name = Lever;
			packageProductDependencies = (
				{', '.join(product_refs)},
			);
			productName = Lever;
			productReference = {ID_PRODUCT_APP} /* Lever.app */;
			productType = "com.apple.product-type.application";
		}};
/* End PBXNativeTarget section */

/* Begin PBXProject section */
		{ID_PROJECT} /* Project object */ = {{
			isa = PBXProject;
			attributes = {{
				BuildIndependentTargetsInParallel = 1;
				LastSwiftUpdateCheck = 1600;
				LastUpgradeCheck = 1600;
			}};
			buildConfigurationList = {ID_PROJ_CONFIG_LIST} /* Build configuration list for PBXProject "Lever" */;
			compatibilityVersion = "Xcode 14.0";
			developmentRegion = en;
			hasScannedForEncodings = 0;
			knownRegions = (
				en,
				"zh-Hans",
				Base,
			);
			mainGroup = {ID_MAIN_GROUP};
			packageReferences = (
				{', '.join(package_refs)},
			);
			productRefGroup = {ID_PRODUCTS_GROUP} /* Products */;
			projectDirPath = "";
			projectRoot = "";
			targets = (
				{ID_TARGET} /* Lever */,
                {widget},
                {nse},
                {share},
			);
		}};
/* End PBXProject section */

/* Begin PBXResourcesBuildPhase section */
		{ID_RESOURCES_PHASE} /* Resources */ = {{
			isa = PBXResourcesBuildPhase;
			buildActionMask = 2147483647;
			files = (
{chr(10).join(resource_build_entries)}
			);
			runOnlyForDeploymentPostprocessing = 0;
		}};
/* End PBXResourcesBuildPhase section */

/* Begin PBXSourcesBuildPhase section */
		{ID_SOURCES_PHASE} /* Sources */ = {{
			isa = PBXSourcesBuildPhase;
			buildActionMask = 2147483647;
			files = (
{chr(10).join(source_build_entries)}
			);
			runOnlyForDeploymentPostprocessing = 0;
		}};
/* End PBXSourcesBuildPhase section */

/* Begin PBXVariantGroup section */
{chr(10).join(variant_groups)}
/* End PBXVariantGroup section */

/* Begin XCBuildConfiguration section */
		{ID_PROJ_DEBUG} /* Debug */ = {{
			isa = XCBuildConfiguration;
			buildSettings = {{
				ALWAYS_SEARCH_USER_PATHS = NO;
				CLANG_ENABLE_MODULES = YES;
				CLANG_ENABLE_OBJC_ARC = YES;
				COPY_PHASE_STRIP = NO;
				DEBUG_INFORMATION_FORMAT = dwarf;
				ENABLE_STRICT_OBJC_MSGSEND = YES;
				ENABLE_TESTABILITY = YES;
				GCC_OPTIMIZATION_LEVEL = 0;
				IPHONEOS_DEPLOYMENT_TARGET = 18.0;
				MTL_ENABLE_DEBUG_INFO = INCLUDE_SOURCE;
				ONLY_ACTIVE_ARCH = YES;
				SDKROOT = iphoneos;
				SWIFT_ACTIVE_COMPILATION_CONDITIONS = "DEBUG $(inherited)";
				SWIFT_OPTIMIZATION_LEVEL = "-Onone";
			}};
			name = Debug;
		}};
		{ID_PROJ_RELEASE} /* Release */ = {{
			isa = XCBuildConfiguration;
			buildSettings = {{
				ALWAYS_SEARCH_USER_PATHS = NO;
				CLANG_ENABLE_MODULES = YES;
				CLANG_ENABLE_OBJC_ARC = YES;
				COPY_PHASE_STRIP = NO;
				DEBUG_INFORMATION_FORMAT = "dwarf-with-dsym";
				ENABLE_NS_ASSERTIONS = NO;
				ENABLE_STRICT_OBJC_MSGSEND = YES;
				IPHONEOS_DEPLOYMENT_TARGET = 18.0;
				SDKROOT = iphoneos;
				SWIFT_COMPILATION_MODE = wholemodule;
				SWIFT_OPTIMIZATION_LEVEL = "-O";
				VALIDATE_PRODUCT = YES;
			}};
			name = Release;
		}};
		{ID_TARGET_DEBUG} /* Debug */ = {{
			isa = XCBuildConfiguration;
			buildSettings = {{{common_target_settings}			}};
			name = Debug;
		}};
		{ID_TARGET_RELEASE} /* Release */ = {{
			isa = XCBuildConfiguration;
			buildSettings = {{{common_target_settings}			}};
			name = Release;
		}};
/* End XCBuildConfiguration section */

/* Begin XCConfigurationList section */
		{ID_PROJ_CONFIG_LIST} /* Build configuration list for PBXProject "Lever" */ = {{
			isa = XCConfigurationList;
			buildConfigurations = (
				{ID_PROJ_DEBUG} /* Debug */,
				{ID_PROJ_RELEASE} /* Release */,
			);
			defaultConfigurationIsVisible = 0;
			defaultConfigurationName = Release;
		}};
		{ID_TARGET_CONFIG_LIST} /* Build configuration list for PBXNativeTarget "Lever" */ = {{
			isa = XCConfigurationList;
			buildConfigurations = (
				{ID_TARGET_DEBUG} /* Debug */,
				{ID_TARGET_RELEASE} /* Release */,
			);
			defaultConfigurationIsVisible = 0;
			defaultConfigurationName = Release;
		}};
/* End XCConfigurationList section */

/* Begin XCRemoteSwiftPackageReference section */
{chr(10).join(package_objects)}
/* End XCRemoteSwiftPackageReference section */

/* Begin XCSwiftPackageProductDependency section */
{chr(10).join(product_objects)}
/* End XCSwiftPackageProductDependency section */
	}};
	rootObject = {ID_PROJECT} /* Project object */;
}}
"""

    PROJ_DIR.mkdir(parents=True, exist_ok=True)
    (PROJ_DIR / "project.pbxproj").write_text(pbxproj, encoding="utf-8")

    SCHEMES_DIR.mkdir(parents=True, exist_ok=True)
    scheme = f"""<?xml version="1.0" encoding="UTF-8"?>
<Scheme
   LastUpgradeVersion = "1600"
   version = "1.7">
   <BuildAction
      parallelizeBuildables = "YES"
      buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry
            buildForTesting = "YES"
            buildForRunning = "YES"
            buildForProfiling = "YES"
            buildForArchiving = "YES"
            buildForAnalyzing = "YES">
            <BuildableReference
               BuildableIdentifier = "primary"
               BlueprintIdentifier = "{ID_TARGET}"
               BuildableName = "Lever.app"
               BlueprintName = "Lever"
               ReferencedContainer = "container:Lever.xcodeproj">
            </BuildableReference>
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <LaunchAction
      buildConfiguration = "Debug"
      selectedDebuggerIdentifier = "Xcode.DebuggerFoundation.Debugger.LLDB"
      selectedLauncherIdentifier = "Xcode.DebuggerFoundation.Launcher.LLDB"
      launchStyle = "0"
      useCustomWorkingDirectory = "NO"
      ignoresPersistentStateOnLaunch = "NO"
      debugDocumentVersioning = "YES"
      debugServiceExtension = "internal"
      allowLocationSimulation = "YES">
      <BuildableProductRunnable
         runnableDebuggingMode = "0">
         <BuildableReference
            BuildableIdentifier = "primary"
            BlueprintIdentifier = "{ID_TARGET}"
            BuildableName = "Lever.app"
            BlueprintName = "Lever"
            ReferencedContainer = "container:Lever.xcodeproj">
         </BuildableReference>
      </BuildableProductRunnable>
   </LaunchAction>
   <ArchiveAction
      buildConfiguration = "Release"
      revealArchiveInOrganizer = "YES">
   </ArchiveAction>
</Scheme>
"""
    (SCHEMES_DIR / "Lever.xcscheme").write_text(scheme, encoding="utf-8")
    print(f"Generated {PROJ_DIR} ({len(swift_files)} Swift files, v{marketing_version} build {build_number})")


if __name__ == "__main__":
    generate()
