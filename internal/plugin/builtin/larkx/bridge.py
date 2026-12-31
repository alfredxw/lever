import asyncio
import contextlib
import importlib.util
import json
import os
import re
import secrets
import sys
import threading
import time
from collections import OrderedDict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from urllib.parse import quote as url_quote, urljoin, urlparse


SAFE_RETRY_METHODS = (
    "messages.PullMessagesByIdsRequest",
    "chats.PullChatsByIdsRequest",
    "chats.PullChatChattersRequest",
    "chatters.PullChattersByIdsRequest",
    "feed.PullFeedCardsRequest",
    "messages.PullMessagesByPositionsRequest",
    "thread.PullThreadsByIDsRequest",
    "thread.PullThreadMessagesByPositionsRequest",
    "improto.PullPacketsBySidsRequest",
    "reactions.PullReactionsRequest",
    "reactions.PutReactionRequest",
)


def identifier(value):
    value = str(value or "")
    return value if value.isascii() and value.isdecimal() and not value.startswith("0") else ""


class _PooledRequests:
    def __init__(self, target, post):
        self._target = target
        self.post = post

    def __getattr__(self, name):
        return getattr(self._target, name)


class GatewayHTTP:
    def __init__(self, retry_commands=(), idle_seconds=25, clock=time.monotonic, session_factory=None, requests_module=None):
        import http.cookiejar

        if requests_module is None:
            import requests as requests_module
        self.requests = requests_module
        self.retry_commands = {str(cmd) for cmd in retry_commands}
        self.idle_seconds = idle_seconds
        self.clock = clock
        self.local = threading.local()
        self.lock = threading.Lock()
        self.last_used = 0.0
        self.adapter = None
        if session_factory is None:
            from requests.adapters import HTTPAdapter

            class NoStoreCookies(http.cookiejar.DefaultCookiePolicy):
                def set_ok(self, cookie, request):
                    return False

            policy = NoStoreCookies()
            adapter = HTTPAdapter(pool_connections=4, pool_maxsize=16)
            self.adapter = adapter

            def session_factory():
                session = requests_module.Session()
                session.cookies.set_policy(policy)
                session.mount("https://", adapter)
                session.mount("http://", adapter)
                return session

        self._session_factory = session_factory

    def _session(self):
        session = getattr(self.local, "session", None)
        if session is None:
            session = self._session_factory()
            self.local.session = session
        return session

    def _clear_pool(self):
        if self.adapter is not None:
            self.adapter.poolmanager.clear()

    def post(self, url, **kwargs):
        now = self.clock()
        reused = False
        with self.lock:
            if self.last_used:
                if now - self.last_used > self.idle_seconds:
                    self._clear_pool()
                    self.last_used = 0.0
                else:
                    reused = True
        cmd = str((kwargs.get("headers") or {}).get("x-command") or "")
        try:
            resp = self._session().post(url, **kwargs)
        except self.requests.exceptions.ConnectionError:
            if not reused or cmd not in self.retry_commands:
                raise
            with self.lock:
                self._clear_pool()
                self.last_used = 0.0
            resp = self._session().post(url, **kwargs)
        done = self.clock()
        with self.lock:
            self.last_used = max(self.last_used, done)
        return resp


def install_gateway_http(client, gateway, idle_seconds=25):
    retry_commands = set()
    for method in SAFE_RETRY_METHODS:
        with contextlib.suppress(Exception):
            retry_commands.add(str(gateway.resolve_cmd(method)[0]))
    client_module = sys.modules.get(type(client).__module__)
    target = getattr(client_module, "requests", None) if client_module is not None else None
    if target is None or isinstance(target, _PooledRequests):
        return None
    pooled = GatewayHTTP(retry_commands=retry_commands, idle_seconds=idle_seconds, requests_module=target)
    client_module.requests = _PooledRequests(target, pooled.post)
    return pooled


def cache_chat_info(client, ttl=600, maxsize=512, clock=time.monotonic):
    fetch = getattr(client, "get_chat_info", None)
    if fetch is None:
        return
    entries = OrderedDict()
    lock = threading.Lock()

    def get_chat_info(chat_id):
        key = str(chat_id)
        now = clock()
        with lock:
            item = entries.get(key)
            if item is not None:
                if now - item[0] <= ttl:
                    entries.move_to_end(key)
                    return dict(item[1])
                del entries[key]
        info = fetch(key)
        if isinstance(info, dict) and (info.get("chatMode") or info.get("type")):
            stored = dict(info)
            with lock:
                entries[key] = (clock(), stored)
                entries.move_to_end(key)
                if len(entries) > maxsize:
                    entries.popitem(last=False)
            return dict(stored)
        return info

    client.get_chat_info = get_chat_info


def install_full_push_decoder(decoders, gateway):
    fallback = getattr(decoders, "push_messages", None)
    to_dict = getattr(decoders, "protobuf_to_dict", None) or getattr(gateway, "protobuf_to_dict", None)
    if fallback is None or to_dict is None:
        return False
    try:
        push_cls = gateway.resolve_type("messages.PushMessagesRequest")
    except Exception:
        return False

    def push_messages(payload):
        if not payload:
            return []
        try:
            packet = push_cls()
            packet.ParseFromString(payload)
            at_me_map = dict(packet.messagesAtMe)
            out = []
            for key, item in packet.messages.items():
                raw = to_dict(item)
                msg = decoders.message_dict(raw, at_me=bool(at_me_map.get(raw.get("id")) or at_me_map.get(key)))
                msg["_raw"] = raw
                out.append(msg)
            return out
        except Exception:
            return fallback(payload)

    decoders.push_messages = push_messages
    return True


def install_reaction_push_hook(client, decoders, gateway, archive):
    """Capture reactions.PushReactions (cmd 27) and reactions.PushReactionStatus (cmd 137)
    from both direct WebSocket frames and PullPacketsBySidsRequest responses."""
    if archive is None:
        return False
    to_dict = getattr(decoders, "protobuf_to_dict", None) or getattr(gateway, "protobuf_to_dict", None)
    if to_dict is None:
        return False

    handlers = {}
    for type_name, enqueue_name in (
        ("reactions.PushReactions", "enqueue_reaction_push"),
        ("reactions.PushReactionStatus", "enqueue_reaction_status"),
    ):
        enqueue = getattr(archive, enqueue_name, None)
        if not callable(enqueue):
            continue
        try:
            cmd, _, resp_cls = gateway.resolve_cmd(type_name)
            cls = resp_cls or gateway.resolve_type(type_name)
        except Exception:
            continue
        if cmd and cls is not None:
            handlers[int(cmd)] = (cls, enqueue)

    if not handlers:
        return False

    pull_sids_cmd = None
    with contextlib.suppress(Exception):
        pull_sids_cmd = int(gateway.resolve_cmd("improto.PullPacketsBySidsRequest")[0])

    def dispatch_packet(cmd, payload):
        entry = handlers.get(cmd)
        if entry is None or not isinstance(payload, (bytes, bytearray)) or not payload:
            return
        cls, enqueue = entry
        try:
            parsed = cls()
            parsed.ParseFromString(bytes(payload))
            data = to_dict(parsed)
            if isinstance(data, dict):
                enqueue(data)
        except Exception:
            pass

    installed = False
    orig_parse = getattr(decoders, "parse_ws_frame", None)
    if callable(orig_parse):
        def parse_ws_frame(raw):
            frame_d, packet_d = orig_parse(raw)
            with contextlib.suppress(Exception):
                if isinstance(packet_d, dict) and "json" not in packet_d:
                    cmd = int(packet_d.get("cmd") or 0)
                    if cmd in handlers:
                        dispatch_packet(cmd, packet_d.get("payload"))
            return frame_d, packet_d

        decoders.parse_ws_frame = parse_ws_frame
        installed = True

    orig_api = getattr(client, "api", None)
    if callable(orig_api):
        def api_with_reactions(type_or_cmd, *args, **kwargs):
            resp = orig_api(type_or_cmd, *args, **kwargs)
            with contextlib.suppress(Exception):
                is_pull_sids = (
                    type_or_cmd == "improto.PullPacketsBySidsRequest"
                    or (pull_sids_cmd is not None and str(type_or_cmd) == str(pull_sids_cmd))
                )
                if is_pull_sids and isinstance(resp, dict):
                    packets = resp.get("packets")
                    if isinstance(packets, dict):
                        for pkt in packets.values():
                            if not isinstance(pkt, dict):
                                continue
                            cmd = int(pkt.get("cmd") or 0)
                            if cmd in handlers:
                                dispatch_packet(cmd, pkt.get("payload"))
            return resp

        client.api = api_with_reactions
        installed = True

    return installed


TYPE_POST, TYPE_TEXT, TYPE_IMAGE = 2, 4, 5
RT_TEXT, RT_IMG, RT_PARA, RT_AT, RT_LINK, RT_DOCS, RT_UL, RT_OL, RT_LI, RT_QUOTE, RT_CODE_BLOCK_V2 = 1, 2, 3, 5, 6, 22, 26, 27, 28, 29, 37
SEARCH_HIGHLIGHT_RE = re.compile(r"</?h>")
RT_BOLD = ("fontWeight", "bold")
RT_ITALIC = ("fontStyle", "italic")
RT_ANCHOR_CUSTOM = 3  # AnchorProperty.Scene.CUSTOM_EDIT

MAX_ATTACHMENTS = 8
MAX_IMAGE_BYTES = 5 * 1024 * 1024
MAX_TOTAL_IMAGE_BYTES = 20 * 1024 * 1024
IMAGE_DOWNLOAD_TIMEOUT = 10.0
IMAGE_TOTAL_BUDGET = 20.0
MAX_IMAGE_REDIRECTS = 3
IMAGE_KEY_RE = re.compile(r"^[A-Za-z0-9_.~:-]{1,256}$")
LEADING_IMAGE_CMD_RE = re.compile(r"^((?:\[图片\]\s*)+)(/[^\s\[\]]+)(.*)$", re.DOTALL)
CMD_STUCK_IMAGE_RE = re.compile(r"^(/[^\s\[\]]+)(\[图片\])")

CHATTER_NAME_CACHE_TTL = 600
CHATTER_NAME_CACHE_MAX = 2048
CHAT_PARTICIPANTS_MAX_CHATS = 256
CHAT_PARTICIPANTS_PER_CHAT = 128
CHAT_ROSTER_CACHE_TTL = 600
CHAT_ROSTER_CACHE_MAX = 64
CHAT_ROSTER_LIMIT = 200
CHAT_ROSTER_MAX_PAGES = 3
MAX_AUTO_MENTIONS = 20
MAX_CHATTER_LOOKUP_IDS = 60

_AT_TRIGGER_RE = re.compile(r"(?<![A-Za-z0-9._%+-])@(?=\S)")
_EMAIL_DOMAIN_FOLLOW_RE = re.compile(r"^\.[A-Za-z]")
_EXPLICIT_AT_RE = re.compile(
    r"""<at\s+(?:user_id|id)\s*=\s*(?:"(\d+)"|'(\d+)'|(\d+))\s*>([^<\n]{0,128})</at>""",
    re.IGNORECASE,
)
_RESERVED_MENTION_NAMES = frozenset({"all", "所有人", "everyone", "here"})

# CodeBlockV2Property.Language; unknown languages default to PLAIN_TEXT (0).
CODE_LANGS = {
    "text": 0, "txt": 0, "plain": 0, "plaintext": 0, "plain_text": 0, "log": 0,
    "abap": 1,
    "ada": 2,
    "apache": 3, "apacheconf": 3,
    "apex": 4,
    "asm": 5, "assembly": 5, "nasm": 5,
    "bash": 6, "sh": 6, "zsh": 6, "fish": 6, "console": 6,
    "cs": 7, "csharp": 7, "c#": 7, "c_sharp": 7,
    "cpp": 8, "c++": 8, "cc": 8, "cxx": 8, "hpp": 8, "hh": 8,
    "c": 9, "h": 9,
    "cmake": 10,
    "cobol": 11,
    "css": 12,
    "coffee": 13, "coffeescript": 13, "coffee_script": 13,
    "d": 14,
    "dart": 15,
    "delphi": 16, "pascal": 16,
    "diff": 17, "patch": 17,
    "django": 18, "jinja": 18, "jinja2": 18,
    "dockerfile": 19, "docker": 19, "docker_file": 19,
    "erlang": 20, "erl": 20,
    "fortran": 21, "f90": 21,
    "gherkin": 22, "cucumber": 22,
    "go": 23, "golang": 23,
    "graphql": 24, "gql": 24,
    "groovy": 25, "gradle": 25,
    "html": 26, "htm": 26, "xhtml": 26, "vue": 26, "svelte": 26,
    "htmlbars": 27, "handlebars": 27, "hbs": 27,
    "http": 28,
    "haskell": 29, "hs": 29,
    "json": 30, "jsonc": 30, "json5": 30, "jsonl": 30,
    "java": 31,
    "js": 32, "javascript": 32, "jsx": 32, "mjs": 32, "cjs": 32,
    "julia": 33, "jl": 33,
    "kotlin": 34, "kt": 34, "kts": 34,
    "latex": 35, "tex": 35,
    "lisp": 36, "elisp": 36, "cl": 36,
    "lua": 37,
    "matlab": 38,
    "makefile": 39, "make": 39, "mk": 39,
    "markdown": 40, "md": 40, "mdx": 40,
    "nginx": 41, "nginxconf": 41,
    "objc": 42, "obj-c": 42, "objectivec": 42, "objective-c": 42, "objective_c": 42,
    "glsl": 43,
    "php": 44,
    "perl": 45, "pl": 45,
    "powershell": 46, "ps1": 46, "pwsh": 46,
    "prolog": 47,
    "properties": 48, "ini": 48, "conf": 48, "cfg": 48, "env": 48, "dotenv": 48,
    "protobuf": 49, "proto": 49,
    "py": 50, "python": 50, "python3": 50, "pyi": 50,
    "r": 51,
    "ruby": 52, "rb": 52,
    "rust": 53, "rs": 53,
    "sas": 54,
    "scss": 55, "sass": 55, "less": 55,
    "sql": 56, "mysql": 56, "postgresql": 56, "postgres": 56, "sqlite": 56, "plsql": 56,
    "scala": 57,
    "scheme": 58, "scm": 58,
    "shell": 59,
    "solidity": 60, "sol": 60,
    "swift": 61,
    "toml": 62,
    "thrift": 63,
    "ts": 64, "typescript": 64, "tsx": 64,
    "vbscript": 65, "vbs": 65,
    "vb": 66, "visualbasic": 66, "visual_basic": 66, "vbnet": 66,
    "xml": 67, "svg": 67, "plist": 67, "xsl": 67, "xsd": 67,
    "yaml": 68, "yml": 68,
}
DEFAULT_CODE_LANG = 0

FENCE_BACKTICK_RE = re.compile(r"^[ \t]*(`{3,})[ \t]*([^\s`]*)(?:[ \t]+[^`]*)?$")
FENCE_TILDE_RE = re.compile(r"^[ \t]*(~{3,})[ \t]*([^\s~]*).*$")
HEADING_RE = re.compile(r"^[ \t]*#{1,6}[ \t]+(.+?)(?:[ \t]+#+[ \t]*)?$")
RULE_RE = re.compile(r"^[ \t]*([-*_])(?:[ \t]*\1){2,}[ \t]*$")
QUOTE_RE = re.compile(r"^[ \t]*>[ \t]?(.*)$")
UL_ITEM_RE = re.compile(r"^([ \t]*)[-*+][ \t]+(\S.*)$")
OL_ITEM_RE = re.compile(r"^([ \t]*)(\d{1,9})[.)][ \t]+(\S.*)$")
TASK_CHECKED_RE = re.compile(r"^\[[xX]\][ \t]+(.+)$")
TASK_UNCHECKED_RE = re.compile(r"^\[ \][ \t]+(.+)$")
TABLE_SEP_CELL_RE = re.compile(r"^:?-{1,}:?$")

# Inline Markdown tokens. Inline code is matched first so formatting/URLs inside backticks stay literal.
# Use local (?i:https?) instead of global re.I to avoid Python's Unicode case-folding bug on non-ASCII negated classes.
LINK_DEST = r"(?:<[^<>\s]{1,4000}>|(?!<)(?:[^\s()]|\([^\s()]*\)){1,4000})"
LINK_TITLE = r"(?:[ \t]+(?:\"[^\"\n]*\"|'[^'\n]*'))?"
INLINE_CODE_OR_LINK = (
    r"``(?:[^`\n]|`(?!`))+``"
    r"|`[^`\n]+`"
    rf"|!?\[[^\[\]\n]{{1,400}}\]\([ \t]*{LINK_DEST}{LINK_TITLE}[ \t]*\)"
)
# Allow Unicode names and paths, leaving surrounding CJK punctuation and emoji outside the link.
BARE_URL = r"(?i:https?)://[\w./:%?#@!$&'()*+,;=~\[\]-]{1,4000}"
BARE_DOMAIN = (
    r"(?<![A-Za-z0-9_@/:.-])"
    r"[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?"
    r"(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+"
    r"(?::\d+)?"
    r"(?:[/?#][\w./:%?#@!$&'()*+,;=~\[\]-]{0,4000}|(?![A-Za-z0-9_@-]|\.[A-Za-z0-9_-]|:\d))"
)
INLINE_RE = re.compile(
    f"({INLINE_CODE_OR_LINK}"
    r"|\*\*\*(?=\S)[^\n]+?(?<=\S)\*\*\*"
    r"|\*\*(?=\S)[^\n]+?(?<=\S)\*\*"
    r"|(?<!\w)__(?=\S)[^\n]+?(?<=\S)__(?!\w)"
    r"|(?<!\*)\*(?![*\s])[^\n]+?(?<![\s*])\*(?!\*)"
    r"|(?<![\w_])_(?![_\s])[^_\n]*?(?<=\S)_(?![\w_])"
    f"|{BARE_URL})"
)
SDK_LINK_RE = re.compile(f"{INLINE_CODE_OR_LINK}|(?P<url>{BARE_URL})")
BARE_DOMAIN_SCAN_RE = re.compile(f"{INLINE_CODE_OR_LINK}|{BARE_URL}|(?P<domain>{BARE_DOMAIN})")
LINK_MD_RE = re.compile(
    rf"^(!?)\[([^\[\]]*)\]\([ \t]*({LINK_DEST}){LINK_TITLE}[ \t]*\)$"
)
HTTP_URL_RE = re.compile(r"^(?i:https?)://[^/\s]")
HOST_LABEL_RE = re.compile(r"^[^\W_](?:(?:[^\W_]|-){0,61}[^\W_])?$")
UNICODE_TLD_RE = re.compile(r"^[^\W_\d]{2,24}$")
# Unambiguous web TLDs accepted without a scheme in Markdown links (excluding common source/doc file extensions).
WEB_TLDS = frozenset({
    "com", "org", "net", "edu", "gov", "mil", "int", "info", "biz", "name", "pro", "mobi", "tel", "asia",
    "dev", "app", "io", "ai", "co", "xyz", "site", "online", "tech", "cloud", "page", "link", "wiki",
    "blog", "news", "shop", "store", "run", "tools", "codes", "build", "design", "studio", "space",
    "world", "today", "live", "work", "top", "vip", "club", "icu", "pub", "fun", "one", "art", "bot",
    "chat", "docs", "help", "guide", "hub", "lab", "labs", "network", "systems", "solutions", "services",
    "agency", "digital", "media", "press", "email", "social", "team", "group", "center", "zone", "plus",
    "now", "new", "box", "fyi", "moe", "win", "wang", "xin", "ren", "red", "blue", "ink", "ltd", "inc",
    "cn", "hk", "tw", "jp", "kr", "sg", "uk", "de", "fr", "eu", "au", "ca", "us", "nl", "se", "ch", "nz",
    "br", "ru", "ua", "cz", "dk", "fi", "no", "ie", "pt", "gr", "tr", "il", "ae", "sa", "za", "mx", "ar",
    "cl", "pe", "th", "vn", "my", "ph", "me", "tv", "gg", "fm", "ly", "to", "im", "vc", "ac", "be", "it",
    "id", "at", "is",
})
# TLDs that collide with common filenames (e.g. bridge.py, README.md, install.sh) or internal hosts:
# only treat as web URLs without a scheme when followed by a /path or ?query.
PATH_ONLY_TLDS = frozenset({
    "so", "sh", "cc", "py", "md", "rs", "pl", "ml", "in", "am", "as", "es", "la", "pm", "ps",
    "internal", "local", "lan", "corp", "home", "intranet",
})
# Tighter subset for bare scheme-less URLs in reply suffixes (avoids linkifying prose like hello.world).
BARE_WEB_TLDS = frozenset({
    "com", "org", "net", "edu", "gov", "cn", "hk", "tw", "jp", "kr", "sg", "uk", "de", "fr", "eu",
    "au", "ca", "us", "io", "ai", "dev", "app", "co", "xyz", "site", "online", "tech", "cloud", "wiki",
    "me", "tv", "gg",
})
_URL_TRAILING_PUNCT = set("?!.,:;*_~'\"")
_URL_CLOSE_BRACKETS = {")": "(", "]": "[", "}": "{"}


def _match_fence_open(line):
    match = FENCE_BACKTICK_RE.match(line) or FENCE_TILDE_RE.match(line)
    if not match:
        return None
    fence = match.group(1)
    return fence[0], len(fence), match.group(2).strip()


def _is_fence_close(line, fence_char, fence_len):
    stripped = line.strip()
    return len(stripped) >= fence_len and set(stripped) == {fence_char}


def _split_table_row(line):
    text = line.strip()
    if text.startswith("|"):
        text = text[1:]
    if text.endswith("|") and not text.endswith("\\|"):
        text = text[:-1]
    cells = []
    buf = []
    in_code = False
    i = 0
    while i < len(text):
        ch = text[i]
        if ch == "\\" and i + 1 < len(text) and text[i + 1] == "|":
            buf.append("|")
            i += 2
            continue
        if ch == "`":
            in_code = not in_code
            buf.append(ch)
        elif ch == "|" and not in_code:
            cells.append("".join(buf).strip())
            buf = []
        else:
            buf.append(ch)
        i += 1
    cells.append("".join(buf).strip())
    return cells


def _is_table_separator(line, expected_cols):
    stripped = line.strip()
    if "|" not in stripped or "-" not in stripped:
        return False
    cells = _split_table_row(stripped)
    if not cells or len(cells) != expected_cols:
        return False
    if len(cells) == 1:
        if not (stripped.startswith("|") and stripped.endswith("|")):
            return False
        return bool(re.match(r"^:?-{3,}:?$", cells[0]))
    return all(TABLE_SEP_CELL_RE.match(cell) for cell in cells)


def _trim_bare_url(url):
    while url:
        ch = url[-1]
        if ch in _URL_TRAILING_PUNCT:
            url = url[:-1]
        elif ch in _URL_CLOSE_BRACKETS and url.count(ch) > url.count(_URL_CLOSE_BRACKETS[ch]):
            url = url[:-1]
        else:
            break
    return url


def _normalize_schemeless_url(candidate, *, bare=False):
    if not candidate or candidate[0] in "/.#?@:" or "\\" in candidate:
        return ""
    sep = len(candidate)
    for ch in "/?#":
        pos = candidate.find(ch)
        if 0 <= pos < sep:
            sep = pos
    authority, rest = candidate[:sep], candidate[sep:]
    if not authority or "@" in authority:
        return ""
    host = authority
    if ":" in authority:
        host, _, port = authority.rpartition(":")
        if not host or ":" in host or not (port.isascii() and port.isdigit()) or not (1 <= int(port) <= 65535):
            return ""
    if bare and not host.isascii():
        return ""
    labels = host.split(".")
    if len(labels) < 2 or not all(HOST_LABEL_RE.match(label) for label in labels):
        return ""
    tld = labels[-1]
    tld_lower = tld.lower()
    has_path = rest.startswith("/") or (rest.startswith("?") and len(rest) > 1)
    if tld.isascii():
        is_punycode = tld_lower.startswith("xn--") and len(tld_lower) >= 6
        if not is_punycode and not (tld_lower.isalpha() and 2 <= len(tld_lower) <= 24):
            return ""
        if labels[0].lower() == "www" or is_punycode:
            return "https://" + candidate
        if bare:
            if tld_lower in BARE_WEB_TLDS or (has_path and tld_lower in (WEB_TLDS | PATH_ONLY_TLDS)):
                return "https://" + candidate
            return ""
        if tld_lower in WEB_TLDS or (has_path and tld_lower in PATH_ONLY_TLDS):
            return "https://" + candidate
        return ""
    if not UNICODE_TLD_RE.match(tld):
        return ""
    return "https://" + candidate


def _normalize_link_url(raw_url):
    url = (raw_url or "").strip()
    if len(url) >= 2 and url[0] == "<" and url[-1] == ">":
        url = url[1:-1].strip()
    if not url:
        return ""
    if HTTP_URL_RE.match(url):
        return url
    if url.startswith("//"):
        return _normalize_schemeless_url(url[2:], bare=False)
    return _normalize_schemeless_url(url, bare=False)


def _linkify_bare_domains(text):
    def replace(match):
        raw = match.group("domain")
        if not raw:
            return match[0]
        trimmed = _trim_bare_url(raw)
        url = _normalize_schemeless_url(trimmed, bare=True)
        if not url:
            return raw
        return f"[{trimmed}]({url})" + raw[len(trimmed):]

    return BARE_DOMAIN_SCAN_RE.sub(replace, text)


def _raw_inline_tokens(text, styles=()):
    for index, part in enumerate(INLINE_RE.split(text or "")):
        if not part:
            continue
        if index % 2 == 0:
            yield "text", part, "", styles
        elif part.startswith("``") and part.endswith("``") and len(part) > 4:
            code = part[2:-2]
            if len(code) >= 2 and code[0] == " " and code[-1] == " " and code.strip():
                code = code[1:-1]
            yield "code", code, "", styles
        elif part.startswith("`") and part.endswith("`") and len(part) >= 2:
            yield "code", part[1:-1], "", styles
        elif part[0] in ("!", "["):
            match = LINK_MD_RE.match(part)
            url = _normalize_link_url(match.group(3)) if match else ""
            if not url:
                yield "text", part[0], "", styles
                if len(part) > 1:
                    yield from _raw_inline_tokens(part[1:], styles)
                continue
            raw_label = match.group(2)
            if raw_label.strip():
                inner = list(_inline_tokens(raw_label, styles))
                plain_label = "".join(item[1] for item in inner)
                non_ws = [item[3] for item in inner if item[1].strip()]
                link_styles = styles
                if non_ws:
                    common = set(non_ws[0])
                    for st in non_ws[1:]:
                        common &= set(st)
                    link_styles = tuple(dict.fromkeys(styles + tuple(st for st in non_ws[0] if st in common)))
                yield "link", plain_label or raw_label, url, link_styles
            else:
                yield "url", url, url, styles
        elif len(part) > 6 and part[:3] == part[-3:] == "***":
            yield from _raw_inline_tokens(part[3:-3], styles + (RT_BOLD, RT_ITALIC))
        elif part[:2] in ("**", "__"):
            yield from _raw_inline_tokens(part[2:-2], styles + (RT_BOLD,))
        elif part[0] in ("*", "_"):
            yield from _raw_inline_tokens(part[1:-1], styles + (RT_ITALIC,))
        else:
            url = _trim_bare_url(part)
            yield "url", url, url, styles
            if len(part) > len(url):
                yield "text", part[len(url):], "", styles


def _inline_tokens(text, styles=()):
    pending_text = []
    pending_styles = None
    for kind, content, url, token_styles in _raw_inline_tokens(text, styles):
        if kind == "text":
            if pending_text and pending_styles == token_styles:
                pending_text.append(content)
            else:
                if pending_text:
                    yield "text", "".join(pending_text), "", pending_styles
                pending_text = [content]
                pending_styles = token_styles
        else:
            if pending_text:
                yield "text", "".join(pending_text), "", pending_styles
                pending_text = []
                pending_styles = None
            yield kind, content, url, token_styles
    if pending_text:
        yield "text", "".join(pending_text), "", pending_styles


def _has_inline_markdown(line, linkify_urls):
    return any(kind in ("code", "link") or (linkify_urls and kind == "url") or styles
               for kind, _, _, styles in _inline_tokens(line))


def _format_task_item(text):
    checked = TASK_CHECKED_RE.match(text)
    if checked:
        return "☑ " + checked.group(1)
    unchecked = TASK_UNCHECKED_RE.match(text)
    if unchecked:
        return "☐ " + unchecked.group(1)
    return text


def _starts_table(lines, index):
    if index + 1 >= len(lines) or "|" not in lines[index]:
        return False
    headers = _split_table_row(lines[index])
    return bool(headers) and _is_table_separator(lines[index + 1], len(headers))


def _is_block_start(lines, index):
    raw = lines[index]
    stripped = raw.strip()
    if not stripped:
        return False
    return bool(
        _match_fence_open(raw)
        or RULE_RE.match(raw)
        or HEADING_RE.match(raw)
        or QUOTE_RE.match(raw)
        or UL_ITEM_RE.match(raw)
        or OL_ITEM_RE.match(raw)
        or _starts_table(lines, index)
    )


def parse_markdown_blocks(text, *, linkify_urls=False):
    lines = (text or "").split("\n")
    blocks = []
    is_markdown = False
    normalize_line = _linkify_bare_domains if linkify_urls else (lambda s: s)
    i = 0
    while i < len(lines):
        raw = lines[i]
        stripped = raw.strip()
        if not stripped:
            i += 1
            continue
        fence = _match_fence_open(raw)
        if fence:
            fence_char, fence_len, lang = fence
            body = []
            i += 1
            while i < len(lines) and not _is_fence_close(lines[i], fence_char, fence_len):
                body.append(lines[i])
                i += 1
            if i < len(lines):
                i += 1
            blocks.append(("code", lang, "\n".join(body)))
            is_markdown = True
            continue
        if RULE_RE.match(raw):
            is_markdown = True
            i += 1
            continue
        heading = HEADING_RE.match(raw)
        if heading:
            blocks.append(("heading", normalize_line(heading.group(1).strip())))
            is_markdown = True
            i += 1
            continue
        if QUOTE_RE.match(raw):
            quote_paras = []
            current_lines = []
            while i < len(lines) and QUOTE_RE.match(lines[i]):
                content = QUOTE_RE.match(lines[i]).group(1).strip()
                if not content:
                    if current_lines:
                        quote_paras.append((False, current_lines))
                        current_lines = []
                else:
                    qhead = HEADING_RE.match(content)
                    if qhead:
                        if current_lines:
                            quote_paras.append((False, current_lines))
                            current_lines = []
                        quote_paras.append((True, [normalize_line(qhead.group(1).strip())]))
                    else:
                        current_lines.append(normalize_line(content))
                i += 1
            if current_lines:
                quote_paras.append((False, current_lines))
            if quote_paras:
                blocks.append(("quote", quote_paras))
                is_markdown = True
            continue
        if _starts_table(lines, i):
            headers = [normalize_line(cell) for cell in _split_table_row(lines[i])]
            i += 2
            rows = []
            while i < len(lines):
                row_raw = lines[i]
                if (not row_raw.strip() or "|" not in row_raw or _match_fence_open(row_raw)
                        or RULE_RE.match(row_raw) or HEADING_RE.match(row_raw) or QUOTE_RE.match(row_raw)):
                    break
                rows.append([normalize_line(cell) for cell in _split_table_row(row_raw)])
                i += 1
            blocks.append(("table", headers, rows))
            is_markdown = True
            continue
        ul = UL_ITEM_RE.match(raw)
        ol = OL_ITEM_RE.match(raw)
        if ul or ol:
            ordered = bool(ol)
            start = max(1, min(int(ol.group(2)), 2147483647)) if ol else 1
            items = []
            while i < len(lines):
                match = OL_ITEM_RE.match(lines[i]) if ordered else UL_ITEM_RE.match(lines[i])
                if not match:
                    break
                first_line = match.group(3) if ordered else _format_task_item(match.group(2))
                item_lines = [normalize_line(first_line.strip())]
                i += 1
                while i < len(lines):
                    nxt = lines[i]
                    if not nxt.strip() or not nxt[0].isspace() or _is_block_start(lines, i):
                        break
                    item_lines.append(normalize_line(nxt.strip()))
                    i += 1
                items.append(item_lines)
            if items:
                blocks.append(("ol", start, items) if ordered else ("ul", items))
                is_markdown = True
            continue
        first_para = normalize_line(stripped)
        para_lines = [first_para]
        if not is_markdown and _has_inline_markdown(first_para, linkify_urls):
            is_markdown = True
        i += 1
        while i < len(lines):
            nxt = lines[i]
            s = nxt.strip()
            if not s or _is_block_start(lines, i):
                break
            s = normalize_line(s)
            para_lines.append(s)
            if not is_markdown and _has_inline_markdown(s, linkify_urls):
                is_markdown = True
            i += 1
        blocks.append(("para", para_lines))
    if not blocks:
        return [], False
    return blocks, is_markdown


def _plain_inline(text):
    parts = []
    for kind, content, url, _ in _inline_tokens(text):
        if kind == "link":
            parts.append(url if url.lower() == f"https://{content.lower()}" else f"{content} ({url})")
        else:
            parts.append(content)
    return "".join(parts)


def _table_row_fields(headers, row):
    fields = []
    for idx, cell in enumerate(row):
        if not cell:
            continue
        header = headers[idx] if idx < len(headers) else ""
        fields.append((header, cell))
    return fields


def markdown_plain_text(blocks):
    parts = []
    for block in blocks:
        kind = block[0]
        if kind == "code":
            if block[2]:
                parts.append(block[2])
        elif kind == "heading":
            parts.append(_plain_inline(block[1]))
        elif kind == "quote":
            for _, q_lines in block[1]:
                parts.append("\n".join(_plain_inline(line) for line in q_lines))
        elif kind == "ul":
            for item_lines in block[1]:
                parts.append("- " + "\n".join(_plain_inline(line) for line in item_lines))
        elif kind == "ol":
            start = block[1]
            for offset, item_lines in enumerate(block[2]):
                parts.append(f"{start + offset}. " + "\n".join(_plain_inline(line) for line in item_lines))
        elif kind == "table":
            headers, rows = block[1], block[2]
            emitted = False
            for row in rows:
                fields = _table_row_fields(headers, row)
                if not fields:
                    continue
                emitted = True
                cells = [f"{_plain_inline(h)}：{_plain_inline(c)}" if h else _plain_inline(c) for h, c in fields]
                parts.append("- " + " ｜ ".join(cells))
            if not emitted:
                hdrs = [_plain_inline(h) for h in headers if h]
                if hdrs:
                    parts.append(" ｜ ".join(hdrs))
        elif kind == "para":
            parts.append("\n".join(_plain_inline(line) for line in block[1]))
    return "\n".join(parts).strip()


def _prepare_reply_parts(raw_text, signature=""):
    text = (raw_text or "").replace("\r\n", "\n").replace("\r", "\n").strip()
    if not text:
        return "", [], False, []
    blocks, use_markdown = parse_markdown_blocks(text)
    visible = markdown_plain_text(blocks) if use_markdown else text
    if text.startswith("/") or visible.lstrip().startswith("/"):
        lines = text.split("\n")
        first_non_empty = next((idx for idx, line in enumerate(lines) if line.strip()), 0)
        if use_markdown and _is_block_start(lines, first_non_empty):
            text = "AI ·\n\n" + text
        else:
            text = "AI · " + text
        blocks, use_markdown = parse_markdown_blocks(text)
    body_blocks = list(blocks)
    signature = signature.replace("\r\n", "\n").replace("\r", "\n").strip()
    if signature:
        if not signature.startswith("——"):
            gap = "\n\n" if _is_block_start(signature.split("\n"), 0) else " "
            signature = "——" + gap + signature
        # Parse independently so an unfinished code fence in the answer cannot swallow the footer.
        footer, rich_footer = parse_markdown_blocks(signature, linkify_urls=True)
        if not use_markdown:
            blocks = [("para", text.split("\n"))]
        blocks.extend(footer)
        text += "\n\n" + (markdown_plain_text(footer) if rich_footer else signature)
        use_markdown = use_markdown or rich_footer
    return text, blocks, use_markdown, body_blocks


def prepare_reply(raw_text, signature=""):
    text, blocks, use_markdown, _ = _prepare_reply_parts(raw_text, signature)
    return text, blocks, use_markdown


def _normalize_mentions(raw):
    out = []
    seen = set()
    for item in raw or ():
        if not isinstance(item, dict):
            continue
        uid = identifier(item.get("userId") or item.get("user_id"))
        name = " ".join(str(item.get("name") or "").split())[:128]
        if not uid or not name or uid in seen:
            continue
        seen.add(uid)
        out.append({"user_id": uid, "name": name})
    return out


def _is_mention_word_char(ch):
    return bool(ch) and (ch.isalnum() or ch in ("_", "-"))


def _mention_right_boundary_ok(tail, end):
    if end >= len(tail):
        return True
    if _EMAIL_DOMAIN_FOLLOW_RE.match(tail[end:]):
        return False
    return not _is_mention_word_char(tail[end])


def _clean_chatter_name(value):
    return " ".join(str(value or "").split())[:128]


def _extract_explicit_at_matches(text):
    """Find valid numeric <at id="uid">label</at> tags in text -> [(start, end, uid, label)]."""
    if not text or "<at" not in text.lower():
        return []
    out = []
    for match in _EXPLICIT_AT_RE.finditer(text):
        uid = identifier(match.group(1) or match.group(2) or match.group(3))
        if not uid:
            continue
        label = _clean_chatter_name(match.group(4).lstrip("@"))
        out.append((match.start(), match.end(), uid, label))
    return out


def _strip_explicit_at_tags(text, resolved_names=None):
    if not text or "<at" not in text.lower():
        return text
    names = resolved_names or {}

    def repl(match):
        uid = identifier(match.group(1) or match.group(2) or match.group(3))
        if not uid:
            return match.group(0)
        label = _clean_chatter_name(match.group(4).lstrip("@")) or names.get(uid) or uid
        return "@" + label

    out = []
    fence = None
    for line in text.splitlines(keepends=True):
        if fence is not None:
            out.append(line)
            if _is_fence_close(line, fence[0], fence[1]):
                fence = None
            continue
        opened = _match_fence_open(line)
        if opened is not None:
            fence = opened
            out.append(line)
            continue
        parts = []
        cursor = 0
        for tok in re.finditer(INLINE_CODE_OR_LINK, line):
            if tok.start() > cursor:
                parts.append(_EXPLICIT_AT_RE.sub(repl, line[cursor:tok.start()]))
            parts.append(tok.group(0))
            cursor = tok.end()
        if cursor < len(line):
            parts.append(_EXPLICIT_AT_RE.sub(repl, line[cursor:]))
        out.append("".join(parts))
    return "".join(out)


def _split_named_mentions(text, entries):
    if not text or not entries or "@" not in text:
        return [("text", text)] if text else []
    out = []
    cursor = 0
    pos = 0
    n = len(text)
    while pos < n:
        match = _AT_TRIGGER_RE.search(text, pos)
        if not match:
            break
        at_pos = match.start()
        tail = text[at_pos + 1:]
        hit = None
        for name, uid, display in entries:
            if tail.startswith(name) and _mention_right_boundary_ok(tail, len(name)):
                hit = (len(name), uid, display)
                break
        if hit is not None:
            name_len, uid, display = hit
            if at_pos > cursor:
                out.append(("text", text[cursor:at_pos]))
            out.append(("at", (uid, display)))
            cursor = at_pos + 1 + name_len
            pos = cursor
        else:
            pos = at_pos + 1
    if cursor < n:
        out.append(("text", text[cursor:]))
    return out


def _split_mentions(text, mentions, *, allow_explicit_tags=False, explicit_at_names=None):
    if not text:
        return []
    entries = []
    seen_names = set()
    for m in mentions or ():
        uid = identifier(m.get("user_id") or m.get("userId"))
        name = m.get("name") or ""
        if not uid or not name or name in seen_names:
            continue
        seen_names.add(name)
        entries.append((name, uid, m.get("display_name") or name))
    entries.sort(key=lambda item: len(item[0]), reverse=True)

    explicit = _extract_explicit_at_matches(text) if allow_explicit_tags else []
    if not explicit:
        return _split_named_mentions(text, entries) if entries else [("text", text)]

    names = explicit_at_names or {}
    out = []
    cursor = 0
    for start, end, uid, label in explicit:
        if start > cursor:
            out.extend(_split_named_mentions(text[cursor:start], entries))
        display = label or names.get(uid) or uid
        out.append(("at", (uid, display)))
        cursor = end
    if cursor < len(text):
        out.extend(_split_named_mentions(text[cursor:], entries))
    return out


def _blocks_plain_text_segments(blocks):
    segments = []

    def add_line(line):
        for kind, content, _, _ in _inline_tokens(line):
            if kind == "text" and content:
                segments.append(content)

    for block in blocks:
        kind = block[0]
        if kind == "heading":
            add_line(block[1])
        elif kind == "quote":
            for _, q_lines in block[1]:
                for line in q_lines:
                    add_line(line)
        elif kind == "ul":
            for item_lines in block[1]:
                for line in item_lines:
                    add_line(line)
        elif kind == "ol":
            for item_lines in block[2]:
                for line in item_lines:
                    add_line(line)
        elif kind == "table":
            for cell in block[1]:
                add_line(cell)
            for row in block[2]:
                for cell in row:
                    add_line(cell)
        elif kind == "para":
            for line in block[1]:
                add_line(line)
    return segments


def _mention_spans_in_segments(segments, name):
    """All boundary-valid occurrences of '@name' across text segments -> [(seg_idx, start, end)]."""
    needle = "@" + name
    nlen = len(needle)
    spans = []
    for seg_idx, seg in enumerate(segments):
        if needle not in seg:
            continue
        pos = 0
        while True:
            idx = seg.find(needle, pos)
            if idx < 0:
                break
            pos = idx + 1
            if idx > 0 and (seg[idx - 1].isascii() and (seg[idx - 1].isalnum() or seg[idx - 1] in "._%+-")):
                continue
            end = idx + nlen
            if not _mention_right_boundary_ok(seg[idx + 1:], len(name)):
                continue
            spans.append((seg_idx, idx, end))
    return spans


def _spans_overlap(a, b):
    return a[0] == b[0] and a[1] < b[2] and a[2] > b[1]


def _match_context_mentions(segments, candidates, limit=MAX_AUTO_MENTIONS):
    """Match exact @display_name occurrences against known chat candidates (name -> set of numeric uids).
    Unrecognized or ambiguous names stay plain text, and shorter names overlapping an ambiguous longer
    name are skipped so rendering never mis-mentions inside an ambiguous span."""
    if not segments or not candidates:
        return []
    by_uid = {}
    matched_claimed = []
    ambiguous_claimed = []
    for name, uids in sorted(candidates.items(), key=lambda kv: len(kv[0]), reverse=True):
        if not name or name.lower() in _RESERVED_MENTION_NAMES:
            continue
        raw_spans = _mention_spans_in_segments(segments, name)
        if not raw_spans:
            continue
        unclaimed = [
            sp for sp in raw_spans
            if not any(_spans_overlap(sp, cl) for cl in matched_claimed)
            and not any(_spans_overlap(sp, cl) for cl in ambiguous_claimed)
        ]
        if not unclaimed:
            continue
        if len(uids) != 1:
            ambiguous_claimed.extend(unclaimed)
            continue
        if any(_spans_overlap(sp, amb) for sp in raw_spans for amb in ambiguous_claimed):
            continue
        uid = next(iter(uids))
        if uid not in by_uid:
            by_uid[uid] = name
            matched_claimed.extend(unclaimed)
            if len(by_uid) >= limit:
                break
    return [{"user_id": uid, "name": name} for uid, name in by_uid.items()]


def _extract_public_chatter_names(chatter):
    if not isinstance(chatter, dict):
        return ()
    out = []
    seen = set()
    for field in ("localizedName", "displayName", "name", "enUsName", "enName"):
        val = _clean_chatter_name(chatter.get(field))
        if val and "@" not in val and val not in seen:
            seen.add(val)
            out.append(val)
    return tuple(out)


def _at_property_pair(prop, at_prop_cls=None):
    uid = ""
    content = ""
    if isinstance(prop, (bytes, bytearray)) and prop and at_prop_cls is not None:
        try:
            parsed = at_prop_cls.FromString(bytes(prop))
        except Exception:
            return "", ""
        uid = identifier(getattr(parsed, "userId", ""))
        content = getattr(parsed, "content", "") or ""
    elif isinstance(prop, dict):
        uid = identifier(prop.get("userId") or prop.get("user_id"))
        content = prop.get("content") or ""
    if not uid:
        return "", ""
    label = _clean_chatter_name(str(content).lstrip("@"))
    return uid, label


def extract_rich_text_mentions(rich_text_dict, at_prop_cls=None):
    if not isinstance(rich_text_dict, dict):
        return []
    elements = rich_text_dict.get("elements")
    dictionary = elements.get("dictionary") if isinstance(elements, dict) else None
    if not isinstance(dictionary, dict) or not dictionary:
        return []
    out = []
    seen = set()
    for node in dictionary.values():
        if not isinstance(node, dict):
            continue
        if node.get("tag") in (RT_AT, "AT", "5"):
            uid, label = _at_property_pair(node.get("property"), at_prop_cls)
            if uid and (uid, label) not in seen:
                seen.add((uid, label))
                out.append((uid, label))
    return out


def extract_message_mentions(raw, decoded, at_prop_cls=None):
    user_ids = []
    seen_uids = set()
    labels = {}

    def add_uid(value, label=""):
        uid = identifier(value)
        if not uid:
            return
        if uid not in seen_uids:
            seen_uids.add(uid)
            user_ids.append(uid)
        if label and "@" not in label:
            labels.setdefault(uid, set()).add(label)

    if isinstance(decoded, dict):
        add_uid(decoded.get("from_id"))
        data = decoded.get("content_data")
        if isinstance(data, dict) and decoded.get("msg_type") in (TYPE_POST, TYPE_TEXT):
            for uid, label in extract_rich_text_mentions(data.get("richText"), at_prop_cls):
                add_uid(uid, label)
    if isinstance(raw, dict):
        add_uid(raw.get("fromId"))
        for key in ("atUserIdList", "atChatterIds", "at_chatter_ids", "atUserIds"):
            for item in raw.get(key) or ():
                add_uid(item)
    return user_ids, labels


def _strip_search_highlights(value, limit=160):
    cleaned = SEARCH_HIGHLIGHT_RE.sub("", str(value or ""))
    return " ".join(cleaned.split())[:limit]


def _normalize_unix_seconds(value):
    try:
        ts = int(value or 0)
    except (TypeError, ValueError):
        return 0
    if ts > 10_000_000_000:
        ts //= 1000
    return max(0, ts)


class _RichTextBuilder:
    def __init__(self, rich, element_cls, mentions=(), id_factory=None, *, allow_explicit_tags=False, explicit_at_names=None):
        self.rich = rich
        self.E = element_cls
        self.mentions = list(mentions or ())
        self.mention_names = {}
        for m in self.mentions:
            uid = identifier(m.get("user_id") or m.get("userId"))
            if uid and uid not in self.mention_names:
                self.mention_names[uid] = m.get("display_name") or m.get("name") or uid
        self.id_factory = id_factory
        self.allow_explicit_tags = bool(allow_explicit_tags)
        self.explicit_at_names = dict(explicit_at_names or {})
        self.at_user_ids = []
        self.n = 0
        self.inner = []
        self.style_index = {}

    def node(self, tag, prop=b"", children=(), styles=()):
        self.n += 1
        eid = str(self.id_factory()) if callable(self.id_factory) else str(self.n)
        el = self.rich.elements.dictionary[eid]
        el.tag = tag
        el.property = prop
        if children:
            el.childIds.extend(children)
        els = self.rich.elements
        for name, value in dict(styles).items():
            el.style[name] = value
            if (name, value) not in self.style_index:
                self.style_index[(name, value)] = len(els.styles)
                els.styles.add(name=name, value=value)
            els.styleRefs[name].styleIds.append(self.style_index[(name, value)])
        return eid

    def text(self, s, styles=()):
        self.inner.append(s)
        return self.node(RT_TEXT, self.E.TextProperty(content=s).SerializeToString(), styles=styles)

    def at(self, user_id, label=None):
        uid = identifier(user_id)
        name = label or self.mention_names.get(uid) or self.explicit_at_names.get(uid) or uid
        self.inner.append("@" + name)
        eid = self.node(RT_AT, self.E.AtProperty(userId=str(uid), content="@" + name).SerializeToString())
        self.rich.atIds.append(eid)
        if uid:
            self.at_user_ids.append(uid)
        return eid

    def lead_mentions(self, text_segments):
        matched_uids = set()
        for seg in text_segments:
            for seg_kind, seg_val in _split_mentions(
                seg,
                self.mentions,
                allow_explicit_tags=self.allow_explicit_tags,
                explicit_at_names=self.explicit_at_names,
            ):
                if seg_kind == "at":
                    matched_uids.add(seg_val[0])
        ids = []
        emitted = set()
        for m in self.mentions:
            uid = identifier(m.get("user_id") or m.get("userId"))
            if uid and uid not in matched_uids and uid not in emitted:
                emitted.add(uid)
                ids.extend((self.at(uid, m.get("display_name") or m.get("name") or uid), self.text(" ")))
        return ids

    def inline(self, line, base_styles=()):
        ids = []
        for kind, content, url, styles in _inline_tokens(line, tuple(base_styles)):
            if kind == "url":
                prop = self.E.AnchorProperty(href=url, content=url, textContent=url)
                ids.append(self.node(RT_LINK, prop.SerializeToString(), styles=styles))
                self.inner.append(url)
            elif kind == "link":
                prop = self.E.AnchorProperty(href=url, content=content, isCustom=True, scene=RT_ANCHOR_CUSTOM)
                ids.append(self.node(RT_LINK, prop.SerializeToString(), styles=styles))
                self.inner.append(content)
            elif kind == "code":
                ids.append(self.text(content, styles))
            elif self.mentions or self.allow_explicit_tags:
                for seg_kind, seg_val in _split_mentions(
                    content,
                    self.mentions,
                    allow_explicit_tags=self.allow_explicit_tags,
                    explicit_at_names=self.explicit_at_names,
                ):
                    if seg_kind == "at":
                        uid, label = seg_val
                        ids.append(self.at(uid, label))
                    else:
                        ids.append(self.text(seg_val, styles))
            else:
                ids.append(self.text(content, styles))
        return ids

    def inline_lines(self, lines, base_styles=()):
        ids = []
        for idx, line in enumerate(lines):
            if idx:
                ids.append(self.text("\n", base_styles))
            ids.extend(self.inline(line, base_styles))
        return ids

    def end_block(self):
        if self.inner and not self.inner[-1].endswith("\n"):
            self.inner.append("\n")


def _code_block_v2_property(element_cls, lang, code):
    cb_cls = element_cls.CodeBlockV2Property
    line_cls = cb_cls.LineContent
    content_cls = cb_cls.Content
    lines = [
        line_cls(contents=[content_cls(content=line, type=0)]) if line else line_cls()
        for line in code.split("\n")
    ]
    return cb_cls(
        language=CODE_LANGS.get(lang.lower(), DEFAULT_CODE_LANG),
        contents=lines,
        wordWrap=True,
        version=0,
    ).SerializeToString()


def fill_text_rich_text(rich, text, element_cls, mentions=(), id_factory=None, *,
                        allow_explicit_tags=False, explicit_at_names=None, out_at_ids=None):
    builder = _RichTextBuilder(
        rich,
        element_cls,
        mentions=mentions,
        id_factory=id_factory,
        allow_explicit_tags=allow_explicit_tags,
        explicit_at_names=explicit_at_names,
    )
    text = text or ""
    ids = builder.lead_mentions([text])
    for seg_kind, seg_val in _split_mentions(
        text,
        builder.mentions,
        allow_explicit_tags=allow_explicit_tags,
        explicit_at_names=explicit_at_names,
    ):
        if seg_kind == "at":
            uid, label = seg_val
            ids.append(builder.at(uid, label))
        else:
            ids.append(builder.text(seg_val))
    if not ids:
        ids.append(builder.text(""))
    rich.elementIds.extend(ids)
    rich.innerText = "".join(builder.inner)
    if out_at_ids is not None:
        out_at_ids.extend(builder.at_user_ids)
    return True


def fill_markdown_rich_text(rich, blocks, element_cls, mentions=(), *,
                            allow_explicit_tags=False, explicit_at_names=None, out_at_ids=None):
    builder = _RichTextBuilder(
        rich,
        element_cls,
        mentions=mentions,
        allow_explicit_tags=allow_explicit_tags,
        explicit_at_names=explicit_at_names,
    )
    root_children = []
    if builder.mentions:
        lead = builder.lead_mentions(_blocks_plain_text_segments(blocks))
        if lead:
            root_children.append(builder.node(RT_PARA, children=lead))
            builder.end_block()
    for block in blocks:
        kind = block[0]
        if kind == "code":
            lang, code = block[1], block[2]
            if code:
                builder.inner.append(code)
            cb = builder.node(RT_CODE_BLOCK_V2, _code_block_v2_property(builder.E, lang, code))
            root_children.append(builder.node(RT_PARA, children=(cb,)))
            builder.end_block()
        elif kind == "heading":
            children = builder.inline(block[1], (RT_BOLD,))
            if children:
                root_children.append(builder.node(RT_PARA, children=children))
                builder.end_block()
        elif kind == "quote":
            paras = []
            for is_head, q_lines in block[1]:
                children = builder.inline_lines(q_lines, (RT_BOLD,) if is_head else ())
                if children:
                    paras.append(builder.node(RT_PARA, children=children))
                    builder.end_block()
            if paras:
                root_children.append(builder.node(RT_QUOTE, children=paras))
        elif kind in ("ul", "ol"):
            ordered = kind == "ol"
            items = block[2] if ordered else block[1]
            li_ids = []
            for item_lines in items:
                children = builder.inline_lines(item_lines)
                if children:
                    li_ids.append(builder.node(RT_LI, children=children))
                    builder.end_block()
            if li_ids:
                if ordered:
                    prop = builder.E.OLProperty(type=0, start=block[1]).SerializeToString()
                    root_children.append(builder.node(RT_OL, prop, children=li_ids))
                else:
                    prop = builder.E.ULProperty(type=0).SerializeToString()
                    root_children.append(builder.node(RT_UL, prop, children=li_ids))
        elif kind == "table":
            headers, rows = block[1], block[2]
            li_ids = []
            for row in rows:
                fields = _table_row_fields(headers, row)
                if not fields:
                    continue
                children = []
                for idx, (header, cell) in enumerate(fields):
                    if idx:
                        children.append(builder.text(" ｜ "))
                    if header:
                        children.extend(builder.inline(header, (RT_BOLD,)))
                        children.append(builder.text("："))
                    children.extend(builder.inline(cell))
                if children:
                    li_ids.append(builder.node(RT_LI, children=children))
                    builder.end_block()
            if li_ids:
                prop = builder.E.ULProperty(type=0).SerializeToString()
                root_children.append(builder.node(RT_UL, prop, children=li_ids))
            else:
                non_empty_headers = [h for h in headers if h]
                if non_empty_headers:
                    children = []
                    for idx, header in enumerate(non_empty_headers):
                        if idx:
                            children.append(builder.text(" ｜ ", (RT_BOLD,)))
                        children.extend(builder.inline(header, (RT_BOLD,)))
                    if children:
                        root_children.append(builder.node(RT_PARA, children=children))
                        builder.end_block()
        elif kind == "para":
            children = builder.inline_lines(block[1])
            if children:
                root_children.append(builder.node(RT_PARA, children=children))
                builder.end_block()
    if not root_children:
        return False
    rich.elementIds.append(builder.node(RT_DOCS, children=root_children))
    rich.innerText = "".join(builder.inner).strip() or " "
    rich.version = 1
    if out_at_ids is not None:
        out_at_ids.extend(builder.at_user_ids)
    return True


def _bold_header_md(header):
    stripped = header.strip()
    if stripped.startswith("**") and stripped.endswith("**") and len(stripped) > 4:
        return stripped
    return f"**{stripped}**"


def render_normalized_markdown(blocks):
    # Older SDKs only recognize explicit http(s) links and ASCII bare URLs.
    def portable_link(match):
        raw = match.group("url")
        if raw:
            if raw.isascii():
                return match[0]
            url = _trim_bare_url(raw)
            return f"[{url}]({url})" + raw[len(url):]
        token = match[0]
        if token[0] in ("!", "["):
            parsed = LINK_MD_RE.match(token)
            if parsed:
                url = _normalize_link_url(parsed.group(3))
                if url:
                    prefix, label = parsed.group(1), parsed.group(2)
                    if label.strip():
                        return f"{prefix}[{label}]({url})"
                    return f"[{url}]({url})" if not url.isascii() else url
        return token

    out = []
    for block in blocks:
        kind = block[0]
        if kind == "code":
            lang, code = block[1], block[2]
            safe_code = "\n".join(
                ("\u200b" + line if line.strip().startswith("```") else line)
                for line in code.split("\n")
            ) if code else ""
            out.append(f"```{lang}\n{safe_code}\n```" if safe_code else f"```{lang}\n```")
        elif kind == "heading":
            out.append(f"## {block[1]}")
        elif kind == "quote":
            q_parts = []
            for is_head, q_lines in block[1]:
                for line in q_lines:
                    q_parts.append("> " + (_bold_header_md(line) if is_head else line))
            out.append("\n".join(q_parts))
        elif kind == "ul":
            out.append("\n".join("- " + " ".join(item_lines) for item_lines in block[1]))
        elif kind == "ol":
            start = block[1]
            out.append("\n".join(f"{start + idx}. " + " ".join(item_lines) for idx, item_lines in enumerate(block[2])))
        elif kind == "table":
            headers, rows = block[1], block[2]
            rendered_rows = []
            for row in rows:
                fields = _table_row_fields(headers, row)
                if not fields:
                    continue
                cells = [f"{_bold_header_md(h)}：{c}" if h else c for h, c in fields]
                rendered_rows.append("- " + " ｜ ".join(cells))
            if rendered_rows:
                out.append("\n".join(rendered_rows))
            else:
                non_empty_headers = [_bold_header_md(h) for h in headers if h]
                if non_empty_headers:
                    out.append(" ｜ ".join(non_empty_headers))
        elif kind == "para":
            out.append("\n".join(block[1]))
        if kind != "code":
            out[-1] = SDK_LINK_RE.sub(portable_link, out[-1])
    return "\n\n".join(part for part in out if part).strip()


def detect_image_extension(data):
    if not data or len(data) < 12:
        return ""
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return ".png"
    if data.startswith(b"\xff\xd8\xff"):
        return ".jpg"
    if data[:6] in (b"GIF87a", b"GIF89a"):
        return ".gif"
    if data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return ".webp"
    return ""


def _valid_image_key(value):
    if not isinstance(value, str):
        return ""
    key = value.strip()
    if not key or ".." in key or not IMAGE_KEY_RE.fullmatch(key):
        return ""
    return key


def _image_property_keys(prop, image_prop_cls=None):
    candidates = []
    if isinstance(prop, (bytes, bytearray)) and prop and image_prop_cls is not None:
        try:
            parsed = image_prop_cls.FromString(bytes(prop))
        except Exception:
            return ()
        image_v2 = getattr(parsed, "image", None)
        candidates.extend([
            getattr(image_v2, "imageKey", "") if image_v2 is not None else "",
            getattr(parsed, "originKey", ""),
            getattr(parsed, "token", ""),
            getattr(parsed, "middleKey", ""),
            getattr(parsed, "thumbKey", ""),
            getattr(getattr(parsed, "middleWebp", None), "key", ""),
            getattr(getattr(parsed, "thumbnailWebp", None), "key", ""),
            getattr(getattr(parsed, "cover", None), "key", ""),
        ])
    elif isinstance(prop, dict):
        image_v2 = prop.get("image") if isinstance(prop.get("image"), dict) else {}
        candidates.extend([
            image_v2.get("imageKey", ""),
            prop.get("originKey", ""),
            prop.get("token", ""),
            prop.get("middleKey", ""),
            prop.get("thumbKey", ""),
            (prop.get("middleWebp") or {}).get("key", "") if isinstance(prop.get("middleWebp"), dict) else "",
            (prop.get("thumbnailWebp") or {}).get("key", "") if isinstance(prop.get("thumbnailWebp"), dict) else "",
            (prop.get("cover") or {}).get("key", "") if isinstance(prop.get("cover"), dict) else "",
        ])
    return tuple(dict.fromkeys(k for k in (_valid_image_key(c) for c in candidates) if k))


def extract_rich_text_images(rich_text_dict, image_prop_cls=None):
    if not isinstance(rich_text_dict, dict):
        return []
    elements = rich_text_dict.get("elements")
    dictionary = elements.get("dictionary") if isinstance(elements, dict) else None
    if not isinstance(dictionary, dict) or not dictionary:
        return []
    out = []
    seen_nodes = set()
    seen_primary = set()

    def walk(node_id):
        if node_id in seen_nodes:
            return
        node = dictionary.get(node_id)
        if not isinstance(node, dict):
            return
        seen_nodes.add(node_id)
        if node.get("tag") in (RT_IMG, "IMG", "2"):
            keys = _image_property_keys(node.get("property"), image_prop_cls)
            if keys and keys[0] not in seen_primary:
                seen_primary.add(keys[0])
                out.append(keys)
        for child in node.get("childIds") or ():
            walk(child)

    roots = [k for k in (rich_text_dict.get("elementIds") or ()) if k in dictionary]
    listed = set(roots)
    roots += [k for k in sorted(dictionary, key=lambda x: int(x) if str(x).isdigit() else 0) if k not in listed]
    for root in roots:
        walk(root)
    return out


def extract_message_images(decoded, image_prop_cls=None):
    if not isinstance(decoded, dict):
        return []
    msg_type = decoded.get("msg_type")
    data = decoded.get("content_data")
    if not isinstance(data, dict):
        return []
    if msg_type in (TYPE_POST, TYPE_TEXT):
        return extract_rich_text_images(data.get("richText"), image_prop_cls)
    if msg_type == TYPE_IMAGE:
        image_v2 = data.get("imageV2") if isinstance(data.get("imageV2"), dict) else {}
        image_v1 = data.get("image") if isinstance(data.get("image"), dict) else {}
        candidates = [
            image_v2.get("imageKey", ""),
            (image_v1.get("origin") or {}).get("key", "") if isinstance(image_v1.get("origin"), dict) else "",
            image_v1.get("key", ""),
            image_v1.get("imageKey", ""),
            (image_v1.get("middle") or {}).get("key", "") if isinstance(image_v1.get("middle"), dict) else "",
            (image_v1.get("thumbnail") or {}).get("key", "") if isinstance(image_v1.get("thumbnail"), dict) else "",
            (image_v1.get("middleWebp") or {}).get("key", "") if isinstance(image_v1.get("middleWebp"), dict) else "",
            (image_v1.get("thumbnailWebp") or {}).get("key", "") if isinstance(image_v1.get("thumbnailWebp"), dict) else "",
        ]
        keys = tuple(dict.fromkeys(k for k in (_valid_image_key(c) for c in candidates) if k))
        return [keys] if keys else []
    return []


def _same_region_host(hostname, domain):
    if not hostname or not domain:
        return False
    host = hostname.lower().rstrip(".")
    dom = domain.lower().lstrip(".")
    return host == dom or host.endswith("." + dom)


def download_feishu_image(auth, chat_id, msg_id, key, *, max_bytes=MAX_IMAGE_BYTES,
                          timeout=IMAGE_DOWNLOAD_TIMEOUT, requests_module=None):
    cookies = getattr(auth, "cookies", None)
    region = getattr(auth, "region", None)
    file_host = getattr(region, "file_host", None)
    domain = getattr(region, "domain", None)
    if not isinstance(cookies, dict) or not cookies or not isinstance(file_host, str) or not file_host:
        return None
    if not _valid_image_key(key):
        return None
    if requests_module is None:
        import requests as requests_module
    url = f"{file_host.rstrip('/')}/download/messages/{msg_id}/keys/{url_quote(key, safe='')}?chat_id={chat_id}"
    deadline = time.monotonic() + max(0.5, float(timeout))
    for _ in range(MAX_IMAGE_REDIRECTS + 1):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return None
        parsed = urlparse(url)
        if parsed.scheme != "https" or not parsed.hostname:
            return None
        send_cookies = cookies if _same_region_host(parsed.hostname, domain) else None
        req_timeout = (min(5.0, remaining), remaining)
        with requests_module.get(url, cookies=send_cookies, timeout=req_timeout, stream=True, allow_redirects=False) as resp:
            if resp.status_code in (301, 302, 303, 307, 308):
                location = resp.headers.get("location") or resp.headers.get("Location")
                if not location:
                    return None
                url = urljoin(url, location)
                continue
            if resp.status_code != 200:
                return None
            content_len = resp.headers.get("content-length") or resp.headers.get("Content-Length")
            if content_len:
                with contextlib.suppress(ValueError):
                    if int(content_len) > max_bytes:
                        return None
            chunks = []
            size = 0
            for chunk in resp.iter_content(65536):
                if not chunk:
                    continue
                size += len(chunk)
                if size > max_bytes or time.monotonic() > deadline:
                    return None
                chunks.append(chunk)
            data = b"".join(chunks)
            ext = detect_image_extension(data)
            if not ext:
                return None
            return data, ext
    return None


class Channel:
    def __init__(self, client, owner, decoders, compose=None, gateway=None, media_dir=None, downloader=None, archive=None):
        self.client = client
        self.owner = owner
        self.decoders = decoders
        self.compose = compose
        self.gateway = gateway
        self.media_dir = Path(media_dir) if media_dir is not None else None
        self.downloader = downloader
        self.archive = archive
        self._cached_image_prop_cls = False
        self._cached_at_prop_cls = False
        self.started = int(time.time())
        self.recent_commands = OrderedDict()
        self.recent_contexts = OrderedDict()
        self.chat_names = OrderedDict()
        self.chatter_names = OrderedDict()
        self.chat_participants = OrderedDict()
        self.chat_rosters = OrderedDict()
        self.receipt_lock = threading.Lock()

    def _image_prop_cls(self):
        if self._cached_image_prop_cls is not False:
            return self._cached_image_prop_cls
        cls = None
        for source in (self.gateway, self.compose, self.decoders):
            lark_all = getattr(source, "_lark_all", None)
            if callable(lark_all):
                with contextlib.suppress(Exception):
                    cls = lark_all().entities.RichTextElement.ImageProperty
                    if cls is not None:
                        break
        self._cached_image_prop_cls = cls
        return cls

    def _at_prop_cls(self):
        if self._cached_at_prop_cls is not False:
            return self._cached_at_prop_cls
        cls = None
        for source in (self.gateway, self.compose, self.decoders):
            lark_all = getattr(source, "_lark_all", None)
            if callable(lark_all):
                with contextlib.suppress(Exception):
                    cls = lark_all().entities.RichTextElement.AtProperty
                    if cls is not None:
                        break
        self._cached_at_prop_cls = cls
        return cls

    def message_images(self, decoded):
        return extract_message_images(decoded, self._image_prop_cls())

    def remember_message_participants(self, chat, raw, decoded=None):
        chat = identifier(chat)
        if not chat:
            return
        if decoded is None and isinstance(raw, dict):
            with contextlib.suppress(Exception):
                decoded = self.decoders.message_dict(raw)
        user_ids, labels = extract_message_mentions(raw, decoded, self._at_prop_cls())
        if not user_ids:
            return
        with self.receipt_lock:
            entry = self.chat_participants.get(chat)
            if entry is None:
                entry = OrderedDict()
                self.chat_participants[chat] = entry
            self.chat_participants.move_to_end(chat)
            while len(self.chat_participants) > CHAT_PARTICIPANTS_MAX_CHATS:
                self.chat_participants.popitem(last=False)
            for uid in user_ids:
                existing = entry.get(uid)
                if existing is None:
                    existing = set()
                    entry[uid] = existing
                entry.move_to_end(uid)
                if uid in labels:
                    existing.update(labels[uid])
                while len(entry) > CHAT_PARTICIPANTS_PER_CHAT:
                    entry.popitem(last=False)

    def _snapshot_chat_participants(self, chat):
        with self.receipt_lock:
            entry = self.chat_participants.get(chat)
            if not entry:
                return [], {}
            self.chat_participants.move_to_end(chat)
            ids = list(reversed(entry.keys()))
            labels = {uid: set(lbls) for uid, lbls in entry.items() if lbls}
            return ids, labels

    def _dm_partner_id(self, chat):
        getter = getattr(self.client, "get_chat_info", None)
        if not callable(getter):
            return ""
        try:
            info = getter(chat)
        except Exception:
            return ""
        if not isinstance(info, dict):
            return ""
        partner = identifier(info.get("p2pChatterId") or info.get("chatterId"))
        if partner:
            return partner
        candidates = info.get("chatterIds") or info.get("userIds") or ()
        other = [identifier(x) for x in candidates if identifier(x) and identifier(x) != self.owner]
        return other[0] if other else ""

    def _cache_chatter_names(self, uid, names, now=None):
        uid = identifier(uid)
        if not uid:
            return
        ts = time.monotonic() if now is None else now
        with self.receipt_lock:
            self.chatter_names[uid] = (ts, tuple(names))
            self.chatter_names.move_to_end(uid)
            while len(self.chatter_names) > CHATTER_NAME_CACHE_MAX:
                self.chatter_names.popitem(last=False)

    def _resolve_chatter_names(self, user_ids):
        now = time.monotonic()
        resolved = {}
        missing = []
        seen = set()
        with self.receipt_lock:
            for raw_uid in user_ids or ():
                uid = identifier(raw_uid)
                if not uid or uid in seen:
                    continue
                seen.add(uid)
                cached = self.chatter_names.get(uid)
                if cached is not None and now - cached[0] <= CHATTER_NAME_CACHE_TTL:
                    self.chatter_names.move_to_end(uid)
                    if cached[1]:
                        resolved[uid] = cached[1]
                else:
                    missing.append(uid)
        if not missing or not hasattr(self.client, "api"):
            return resolved
        lookup = missing[:MAX_CHATTER_LOOKUP_IDS]
        for offset in range(0, len(lookup), 20):
            batch = lookup[offset:offset + 20]
            try:
                resp = self.client.api("chatters.PullChattersByIdsRequest", {"chatterIds": batch})
            except Exception:
                continue
            if not isinstance(resp, dict):
                continue
            entity = resp.get("entity") or resp
            chatters = entity.get("chatters") if isinstance(entity, dict) else None
            if not isinstance(chatters, dict):
                continue
            fetched_at = time.monotonic()
            returned = set()
            for uid, chatter in chatters.items():
                norm = identifier(uid)
                if not norm or not isinstance(chatter, dict):
                    continue
                returned.add(norm)
                names = _extract_public_chatter_names(chatter)
                self._cache_chatter_names(norm, names, fetched_at)
                if names:
                    resolved[norm] = names
            for uid in batch:
                if uid not in returned:
                    self._cache_chatter_names(uid, (), fetched_at)
        return resolved

    def _load_chat_roster(self, chat, limit=CHAT_ROSTER_LIMIT):
        now = time.monotonic()
        with self.receipt_lock:
            cached = self.chat_rosters.get(chat)
            if cached is not None and now - cached[0] <= CHAT_ROSTER_CACHE_TTL:
                self.chat_rosters.move_to_end(chat)
                return list(cached[1][:limit])
        if not hasattr(self.client, "api"):
            return []
        members = []
        seen = set()
        cursor = None
        offset = ""
        succeeded = False
        for _ in range(CHAT_ROSTER_MAX_PAGES):
            remaining = limit - len(members)
            if remaining <= 0:
                break
            params = {"chatId": chat, "needChatters": True, "limit": min(100, max(20, remaining))}
            if cursor:
                params["cursor"] = cursor
            if offset:
                params["offset"] = offset
            try:
                resp = self.client.api("chats.PullChatChattersRequest", params)
            except Exception:
                break
            if not isinstance(resp, dict):
                break
            succeeded = True
            entity = resp.get("entity") or resp
            chatters = entity.get("chatters") if isinstance(entity, dict) else None
            raw_nicks = resp.get("groupNicknames") or (entity.get("groupNicknames") if isinstance(entity, dict) else None) or {}
            nick_by_uid = {}
            if isinstance(raw_nicks, dict):
                for raw_uid, nick in raw_nicks.items():
                    norm = identifier(raw_uid)
                    clean = _clean_chatter_name(nick)
                    if norm and clean and "@" not in clean:
                        nick_by_uid[norm] = clean
            if not isinstance(chatters, dict) or not chatters:
                break
            fetched_at = time.monotonic()
            added = 0
            for raw_uid, chatter in chatters.items():
                if not isinstance(chatter, dict):
                    continue
                norm = identifier(chatter.get("id") or raw_uid)
                if not norm or norm in seen:
                    continue
                seen.add(norm)
                added += 1
                public_names = _extract_public_chatter_names(chatter)
                if public_names:
                    self._cache_chatter_names(norm, public_names, fetched_at)
                real_name = public_names[0] if public_names else ""
                nick = nick_by_uid.get(norm, "")
                display = nick or real_name
                if not display:
                    continue
                raw_type = chatter.get("type")
                is_bot = raw_type in (2, 3, "BOT", "AI") or bool(chatter.get("botConfig"))
                members.append({
                    "id": norm,
                    "name": display,
                    "real_name": real_name,
                    "names": public_names,
                    "is_bot": is_bot,
                })
                if len(members) >= limit:
                    break
            next_cursor = resp.get("nextCursor")
            next_offset = str(resp.get("nextOffset") or "")
            if next_cursor in (None, 0, "0", ""):
                next_cursor = None
            else:
                try:
                    next_cursor = int(next_cursor)
                except (TypeError, ValueError):
                    next_cursor = None
            if (next_cursor is None and not next_offset) or (next_cursor == cursor and next_offset == offset) or added == 0:
                break
            cursor, offset = next_cursor, next_offset
        if succeeded:
            with self.receipt_lock:
                self.chat_rosters[chat] = (time.monotonic(), list(members))
                self.chat_rosters.move_to_end(chat)
                while len(self.chat_rosters) > CHAT_ROSTER_CACHE_MAX:
                    self.chat_rosters.popitem(last=False)
        return members

    def _resolve_reply_mentions(self, chat, raw, origin, body_blocks):
        segments = _blocks_plain_text_segments(body_blocks)
        if not segments:
            return [], False, {}

        # 1. Direct explicit <at id="uid">label</at> tags (works even for users outside the group/chat).
        explicit_uids = []
        missing_label_uids = []
        stripped_segments = []
        has_explicit = False
        for seg in segments:
            matches = _extract_explicit_at_matches(seg)
            if not matches:
                stripped_segments.append(seg)
                continue
            has_explicit = True
            cursor = 0
            for start, end, uid, label in matches:
                if start > cursor:
                    stripped_segments.append(seg[cursor:start])
                explicit_uids.append(uid)
                if not label and uid not in missing_label_uids:
                    missing_label_uids.append(uid)
                cursor = end
            if cursor < len(seg):
                stripped_segments.append(seg[cursor:])

        explicit_at_names = {}
        if missing_label_uids:
            resolved_explicit = self._resolve_chatter_names(missing_label_uids)
            for uid in missing_label_uids:
                names = resolved_explicit.get(uid)
                if names:
                    explicit_at_names[uid] = names[0]

        # 2. Strict @displayName auto-matching limited to known chat members & recent participants.
        if not any("@" in seg for seg in stripped_segments):
            return [], has_explicit, explicit_at_names

        candidates = {}  # exact display name -> set of numeric uids

        def add_candidate(uid, raw_name):
            uid = identifier(uid)
            name = _clean_chatter_name(str(raw_name or "").lstrip("@"))
            if uid and name and "@" not in name and name.lower() not in _RESERVED_MENTION_NAMES:
                candidates.setdefault(name, set()).add(uid)

        self.remember_message_participants(chat, raw)
        refs = [ref for ref in dict.fromkeys((origin.get("parent"), origin.get("thread"))) if ref and ref != origin.get("id")]
        participant_ids, observed_labels = self._snapshot_chat_participants(chat)
        if refs and len(participant_ids) <= 1 and hasattr(self.client, "api"):
            try:
                ref_msgs = self.raw(refs)
            except Exception:
                ref_msgs = {}
            for ref_msg in (ref_msgs or {}).values():
                if ref_msg and self.visible(ref_msg, chat):
                    self.remember_message_participants(chat, ref_msg)
            participant_ids, observed_labels = self._snapshot_chat_participants(chat)

        if origin.get("kind") == "group":
            for member in self._load_chat_roster(chat, limit=CHAT_ROSTER_LIMIT):
                add_candidate(member["id"], member["name"])
                if member.get("real_name") and member["real_name"] != member["name"]:
                    add_candidate(member["id"], member["real_name"])
                for pub_name in member.get("names") or ():
                    add_candidate(member["id"], pub_name)
        elif origin.get("kind") == "dm":
            partner = self._dm_partner_id(chat)
            if partner and partner not in participant_ids:
                participant_ids.append(partner)

        for uid, names in self._resolve_chatter_names(participant_ids).items():
            for pub_name in names:
                add_candidate(uid, pub_name)
        for uid, labels in observed_labels.items():
            for label in labels:
                add_candidate(uid, label)

        named_mentions = _match_context_mentions(stripped_segments, candidates, limit=MAX_AUTO_MENTIONS)
        return named_mentions, has_explicit, explicit_at_names

    def command_text(self, decoded, has_images=None):
        text = self.message_text(decoded)
        if has_images is None:
            has_images = bool(self.message_images(decoded))
        if has_images:
            if not text.startswith("/"):
                match = LEADING_IMAGE_CMD_RE.match(text)
                if match:
                    prefix, cmd, tail = match.group(1), match.group(2), match.group(3)
                    if "\n" in prefix and tail.strip():
                        text = f"{cmd} {prefix.strip()}\n{tail.lstrip()}".strip()
                    else:
                        text = f"{cmd} {prefix.strip()}{tail}".strip()
            text = CMD_STUCK_IMAGE_RE.sub(r"\1 \2", text, count=1)
        return text

    def _download_image(self, chat_id, msg_id, key, *, max_bytes, timeout):
        if self.downloader is not None:
            try:
                result = self.downloader(chat_id, msg_id, key, max_bytes, timeout)
            except Exception:
                return None
            if isinstance(result, (bytes, bytearray)):
                data = bytes(result)
                if len(data) > max_bytes:
                    return None
                ext = detect_image_extension(data)
                return (data, ext) if ext else None
            if isinstance(result, tuple) and len(result) == 2:
                data, ext = bytes(result[0]), result[1]
                if len(data) > max_bytes:
                    return None
                detected = detect_image_extension(data)
                return (data, detected or ext) if detected else None
            return None
        auth = getattr(self.client, "auth", None)
        if auth is None:
            return None
        try:
            return download_feishu_image(auth, chat_id, msg_id, key, max_bytes=max_bytes, timeout=timeout)
        except Exception:
            return None

    def _save_media(self, data, ext):
        if self.media_dir is None:
            return ""
        self.media_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        name = secrets.token_hex(16) + ext
        path = self.media_dir / name
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(data)
        except Exception:
            with contextlib.suppress(OSError):
                path.unlink()
            raise
        return name

    def remember_chat_name(self, chat, info):
        if not isinstance(info, dict):
            return ""
        name = info.get("name")
        if not isinstance(name, str):
            return ""
        name = " ".join(name.split())[:80]
        if not name:
            return ""
        with self.receipt_lock:
            self.chat_names[chat] = name
            self.chat_names.move_to_end(chat)
            if len(self.chat_names) > 512:
                self.chat_names.popitem(last=False)
        return name

    def cached_chat_name(self, chat):
        with self.receipt_lock:
            name = self.chat_names.get(chat, "")
            if name:
                self.chat_names.move_to_end(chat)
            return name

    def raw(self, ids):
        result = self.client.api("messages.PullMessagesByIdsRequest", {"messageIds": ids})
        return {str(item.get("id")): item for item in (result or {}).get("messages", {}).values()}

    @staticmethod
    def visible(raw, chat):
        return (str(raw.get("chatId") or raw.get("channelId") or "") == chat
                and raw.get("status", 1) in (1, "NORMAL", 3, "MODIFIED") and not raw.get("isRemoved"))

    def message_text(self, decoded):
        data = decoded.get("content_data")
        if decoded.get("msg_type") == 2 and isinstance(data, dict):
            body = self.decoders.extract_rich_text(data.get("richText") or {}) or data.get("text", "")
            return "\n".join(filter(None, [data.get("title"), body])).strip()
        return (decoded.get("content") or "").strip()

    def origin(self, raw, chat):
        if not self.visible(raw, chat) or str(raw.get("fromId")) != self.owner or identifier(raw.get("originalSenderId")):
            return None
        decoded = self.decoders.message_dict(raw)
        if decoded["msg_type"] not in (2, 4) or raw.get("fromType") in (2, "2", "BOT") or decoded.get("from_type") == 2:
            return None
        has_images = bool(self.message_images(decoded))
        text = self.command_text(decoded, has_images)
        if not text.startswith("/") or len(text) > 32000:
            return None
        message = identifier(raw["id"])
        kind = decoded["chat_type"]
        if not message or kind not in (1, 2, 3):
            return None
        mode = raw.get("threadMessageType", 0)
        thread = ""
        chat_name = ""
        if mode in (2, "THREAD_REPLY_MESSAGE"):
            thread = identifier(raw.get("threadId"))
            if not thread:
                return None
        elif mode in (1, "THREAD_ROOT_MESSAGE") or kind == 3:
            thread = message
        elif kind == 2:
            info = self.client.get_chat_info(chat)
            if not info or not (info.get("chatMode") or info.get("type")):
                return None
            chat_name = self.remember_chat_name(chat, info)
            if self.decoders.is_thread_chat(info):
                thread = identifier(raw.get("threadId")) or message
        if not chat_name:
            chat_name = self.cached_chat_name(chat)
        parent = identifier(raw.get("parentId")) or identifier(raw.get("rootId"))
        result = {"id": message, "chat": chat, "sender": self.owner, "kind": "dm" if kind == 1 else "group",
                  "text": text, "thread": thread, "parent": parent if parent != message else "",
                  "created": int(raw.get("createTime") or 0)}
        if chat_name:
            result["chatName"] = chat_name
        if has_images:
            result["hasImages"] = True
        self.remember_message_participants(chat, raw, decoded)
        return result

    def fetch_origin(self, chat, message):
        raw = self.raw([message]).get(message)
        return raw, self.origin(raw, chat) if raw else None

    def pushed_origin(self, pushed, chat, message):
        raw = pushed.get("_raw")
        if not isinstance(raw, dict) or identifier(raw.get("id")) != message:
            return self.fetch_origin(chat, message)
        origin = self.origin(raw, chat)
        if not origin:
            return raw, None
        mode = raw.get("threadMessageType", 0)
        if (origin["kind"] == "group" and origin["parent"]
                and mode not in (1, 2, "THREAD_ROOT_MESSAGE", "THREAD_REPLY_MESSAGE")):
            return self.fetch_origin(chat, message)
        return raw, origin

    async def catch_up_recent(self):
        """After a WebSocket reconnect, scan recently updated feed chats for owner
        slash commands that may have arrived during the brief disconnect window."""
        feed_fn = getattr(self.client, "feed_chats", None)
        if not callable(feed_fn) or not hasattr(self.client, "api"):
            return
        since = max(self.started, getattr(self, "last_seen_ts", self.started) - 60)
        try:
            chat_ids = await asyncio.to_thread(lambda: list(feed_fn(since, max_pages=1) or ())[:10])
        except Exception:
            return
        if not chat_ids:
            return
        try:
            chats_resp = await asyncio.to_thread(
                self.client.api, "chats.PullChatsByIdsRequest", {"chatIds": chat_ids}
            ) or {}
        except Exception:
            return
        for cid, info in (chats_resp.get("chats") or {}).items():
            if not isinstance(info, dict):
                continue
            latest = int(info.get("lastMessagePosition") or 0)
            if latest <= 0:
                continue
            positions = list(range(max(1, latest - 9), latest + 1))
            try:
                msgs_resp = await asyncio.to_thread(
                    self.client.api,
                    "messages.PullMessagesByPositionsRequest",
                    {"chatId": str(cid), "positions": positions},
                ) or {}
            except Exception:
                continue
            items = sorted(
                (msgs_resp.get("messages") or {}).values(),
                key=lambda item: int(item.get("createTime") or 0),
            )
            for raw in items:
                created = int(raw.get("createTime") or 0)
                if created < since:
                    continue
                origin = await asyncio.to_thread(self.origin, raw, str(cid))
                if not origin:
                    continue
                if created > getattr(self, "last_seen_ts", self.started):
                    self.last_seen_ts = created
                emit(event="message", message=origin)

    async def incoming(self, pushed):
        if self.archive is not None:
            self.archive.enqueue_push(pushed)
        pushed_chat = identifier(pushed.get("chat_id"))
        if pushed_chat:
            self.remember_message_participants(pushed_chat, pushed.get("_raw"), pushed)
        ts = int(pushed.get("create_time") or 0)
        if ts > getattr(self, "last_seen_ts", self.started):
            self.last_seen_ts = ts
        if (str(pushed.get("from_id")) != self.owner or pushed.get("msg_type") not in (2, 4)
                or ts < self.started
                or not self.command_text(pushed).startswith("/")):
            return
        chat, message = identifier(pushed.get("chat_id")), identifier(pushed.get("msg_id"))
        if not chat or not message:
            return
        raw, origin = await asyncio.to_thread(self.pushed_origin, pushed, chat, message)
        if origin and origin["created"] >= self.started:
            key = (chat, message)
            now = time.monotonic()
            with self.receipt_lock:
                self.recent_commands[key] = now
                self.recent_commands.move_to_end(key)
                if len(self.recent_commands) > 128:
                    self.recent_commands.popitem(last=False)
                self.recent_contexts[key] = (now, raw, origin)
                self.recent_contexts.move_to_end(key)
                if len(self.recent_contexts) > 128:
                    self.recent_contexts.popitem(last=False)
            emit(event="message", message=origin)

    def context(self, raw, origin, limit, include_thread_media=False):
        chat, thread = origin["chat"], origin["thread"]
        seen = {origin["id"]}
        lines = []
        attachments = []
        downloaded_by_key = {}
        label_counts = {}
        total_bytes = 0
        deadline = time.monotonic() + IMAGE_TOTAL_BUDGET

        def collect_images(msg_id, decoded, prefix):
            nonlocal total_bytes
            if self.media_dir is None or not msg_id:
                return []
            attached_names = []
            for keys in self.message_images(decoded):
                existing = next((downloaded_by_key[k] for k in keys if k in downloaded_by_key), None)
                if existing is not None:
                    if existing not in attached_names:
                        attached_names.append(existing)
                    continue
                if len(attachments) >= MAX_ATTACHMENTS or total_bytes >= MAX_TOTAL_IMAGE_BYTES:
                    break
                remaining = deadline - time.monotonic()
                if remaining <= 0.2:
                    break
                cap = min(MAX_IMAGE_BYTES, MAX_TOTAL_IMAGE_BYTES - total_bytes)
                for img_key in keys:
                    remaining = deadline - time.monotonic()
                    if remaining <= 0.2:
                        break
                    downloaded = self._download_image(chat, msg_id, img_key, max_bytes=cap,
                                                      timeout=min(IMAGE_DOWNLOAD_TIMEOUT, remaining))
                    if not downloaded:
                        continue
                    data, ext = downloaded
                    if not data or len(data) > cap or not ext:
                        continue
                    try:
                        saved = self._save_media(data, ext)
                    except OSError:
                        continue
                    if not saved:
                        continue
                    count = label_counts.get(prefix, 0) + 1
                    label_counts[prefix] = count
                    display_name = f"{prefix}-{count}{ext}"
                    attachments.append({"path": saved, "name": display_name})
                    total_bytes += len(data)
                    for alias in keys:
                        downloaded_by_key[alias] = display_name
                    attached_names.append(display_name)
                    break
            return attached_names

        origin_decoded = self.decoders.message_dict(raw)
        self.remember_message_participants(chat, raw, origin_decoded)
        collect_images(origin["id"], origin_decoded, "image")

        def add(item, label, maximum=450, media_prefix=""):
            if not item or not self.visible(item, chat):
                return
            key = str(item.get("id"))
            if key in seen or int(item.get("createTime") or 0) > origin["created"]:
                return
            seen.add(key)
            decoded = self.decoders.message_dict(item)
            self.remember_message_participants(chat, item, decoded)
            attached_names = collect_images(key, decoded, media_prefix) if media_prefix else []
            text = self.message_text(decoded)[:maximum]
            if not text and attached_names:
                text = "[图片]"
            if text:
                entry = {"source": label, "sender": str(decoded.get("from_id") or ""), "text": text}
                if attached_names:
                    entry["attachments"] = attached_names
                lines.append(entry)

        refs = list(dict.fromkeys(key for key in (origin["parent"], thread) if key and key not in seen))
        if refs:
            try:
                sources = self.raw(refs)
            except Exception:
                sources = {}
            for key in refs:
                is_parent = key == origin["parent"]
                media_prefix = "quoted-image" if is_parent else ("topic-image" if include_thread_media else "")
                add(sources.get(key), "引用" if is_parent else "话题根", 2000, media_prefix=media_prefix)
        position = int(raw.get("threadPosition" if thread else "position") or 0)
        positions = list(range(max(0, position - limit), position))
        if positions:
            try:
                if thread:
                    result = self.client.api("thread.PullThreadMessagesByPositionsRequest",
                                             {"threadId": thread, "channelId": chat, "positions": positions,
                                              "onlyVisibleMessages": True, "direction": 1})
                else:
                    result = self.client.api("messages.PullMessagesByPositionsRequest", {"chatId": chat, "positions": positions})
            except Exception:
                result = {}
            for item in sorted((result or {}).get("messages", {}).values(), key=lambda item: int(item.get("createTime") or 0)):
                item_thread = str(item.get("threadId") or "")
                if thread and item_thread != thread and str(item.get("id")) != thread:
                    continue
                if not thread and item.get("threadMessageType") in (2, "THREAD_REPLY_MESSAGE"):
                    continue
                add(item, "前文")
        if self.compose is not None:
            roster = self._load_chat_roster(chat, limit=CHAT_ROSTER_LIMIT) if origin.get("kind") == "group" else []
            roster_names = {m["id"]: m["name"] for m in roster}
            missing_senders = [
                entry["sender"] for entry in lines
                if identifier(entry.get("sender")) and entry["sender"] not in roster_names
            ]
            resolved_senders = self._resolve_chatter_names(missing_senders) if missing_senders else {}
            for entry in lines:
                sid = identifier(entry.get("sender"))
                if not sid:
                    continue
                sname = roster_names.get(sid) or (resolved_senders.get(sid) or ("",))[0]
                if sname:
                    entry["senderName"] = sname
            if roster:
                bots = [m for m in roster if m.get("is_bot")][:20]
                users = [m for m in roster if not m.get("is_bot")][:20]
                summary = [
                    f"{m['name']}[BOT](id={m['id']})" if m.get("is_bot") else f"{m['name']}(id={m['id']})"
                    for m in (bots + users)
                ]
                if summary:
                    lines.append({"source": "群成员", "members": summary})
        return (json.dumps(lines, ensure_ascii=False) if lines else ""), attachments

    def react(self, chat, message, reaction):
        with self.receipt_lock:
            verified = self.recent_commands.pop((chat, message), None)
        if verified is None or time.monotonic() - verified > 30:
            _, origin = self.fetch_origin(chat, message)
            if not origin:
                return {"status": "failed"}
        try:
            result = self.client.api("reactions.PutReactionRequest", {"messageId": message, "reactionType": reaction})
            count = int((result or {}).get("count") or 0)
        except Exception as error:
            status = getattr(getattr(error, "response", None), "status_code", 0)
            return {"status": "failed" if 400 <= status < 500 else "unknown"}
        return {"status": "ok" if count > 0 else "unknown"}

    def _send_managed_text(self, chat, parent_id, root_id, thread, thread_chat, text, mentions=(), *,
                           allow_explicit_tags=False, explicit_at_names=None, fallback_plain_on_4xx=False):
        from google.protobuf.json_format import MessageToDict
        # Build via PutMessageRequest so thread replies keep parentId=message,
        # quoted replies set rootId/parentId without isReplyInThread, and plain replies omit both.
        lark_all = getattr(self.compose, "_lark_all", None)
        has_mentions = bool(mentions or allow_explicit_tags)
        if has_mentions and lark_all is not None:
            request = self.compose.message_request(chat, text="", root_id=thread or None, thread_chat=thread_chat)
            request.type = TYPE_TEXT
            request.content.richText.Clear()
            cid_fn = getattr(self.compose, "generate_request_cid", None)
            emitted_at_ids = []
            fill_text_rich_text(
                request.content.richText,
                text,
                lark_all().entities.RichTextElement,
                mentions=mentions,
                id_factory=cid_fn,
                allow_explicit_tags=allow_explicit_tags,
                explicit_at_names=explicit_at_names,
                out_at_ids=emitted_at_ids,
            )
            emitted_set = set(emitted_at_ids)
            ordered_at_ids = [identifier(m.get("user_id")) for m in (mentions or ())] + emitted_at_ids
            for uid in dict.fromkeys(uid for uid in ordered_at_ids if uid and uid in emitted_set):
                request.atUserIdList.append(int(uid))
        else:
            fallback_text = _strip_explicit_at_tags(text, explicit_at_names) if allow_explicit_tags else text
            kwargs = {"text": fallback_text, "root_id": thread or None, "thread_chat": thread_chat}
            if mentions:
                kwargs["mentions"] = mentions
            request = self.compose.message_request(chat, **kwargs)
        if root_id:
            request.rootId = root_id
        if parent_id:
            request.parentId = parent_id
        try:
            result = self.client.api("messages.PutMessageRequest", MessageToDict(request, preserving_proto_field_name=True))
        except Exception as error:
            status = getattr(getattr(error, "response", None), "status_code", 0)
            if fallback_plain_on_4xx and has_mentions and 400 <= status < 500:
                plain_text = _strip_explicit_at_tags(text, explicit_at_names) if allow_explicit_tags else text
                return self._send_managed_text(chat, parent_id, root_id, thread, thread_chat, plain_text)
            raise
        return ((result or {}).get("message") or {}).get("id")

    def _send_managed_markdown(self, chat, parent_id, root_id, thread, thread_chat, text, blocks, mentions=(), *,
                               allow_explicit_tags=False, explicit_at_names=None, fallback_plain_on_4xx=False):
        from google.protobuf.json_format import MessageToDict
        lark_all = getattr(self.compose, "_lark_all", None)
        if lark_all is not None:
            request = self.compose.message_request(chat, text="", root_id=thread or None, thread_chat=thread_chat)
            request.type = TYPE_POST
            request.content.richText.Clear()
            emitted_at_ids = []
            if not fill_markdown_rich_text(
                request.content.richText,
                blocks,
                lark_all().entities.RichTextElement,
                mentions=mentions,
                allow_explicit_tags=allow_explicit_tags,
                explicit_at_names=explicit_at_names,
                out_at_ids=emitted_at_ids,
            ):
                return self._send_managed_text(
                    chat, parent_id, root_id, thread, thread_chat, text,
                    mentions=mentions,
                    allow_explicit_tags=allow_explicit_tags,
                    explicit_at_names=explicit_at_names,
                    fallback_plain_on_4xx=fallback_plain_on_4xx,
                )
            emitted_set = set(emitted_at_ids)
            ordered_at_ids = [identifier(m.get("user_id")) for m in (mentions or ())] + emitted_at_ids
            for uid in dict.fromkeys(uid for uid in ordered_at_ids if uid and uid in emitted_set):
                request.atUserIdList.append(int(uid))
        else:
            rendered = render_normalized_markdown(blocks)
            if allow_explicit_tags:
                rendered = _strip_explicit_at_tags(rendered, explicit_at_names)
            kwargs = {"markdown": rendered, "root_id": thread or None, "thread_chat": thread_chat}
            if mentions:
                kwargs["mentions"] = mentions
            request = self.compose.message_request(chat, **kwargs)
        if root_id:
            request.rootId = root_id
        if parent_id:
            request.parentId = parent_id
        try:
            result = self.client.api("messages.PutMessageRequest", MessageToDict(request, preserving_proto_field_name=True))
        except Exception as error:
            status = getattr(getattr(error, "response", None), "status_code", 0)
            if 400 <= status < 500:
                return self._send_managed_text(
                    chat, parent_id, root_id, thread, thread_chat, text,
                    mentions=mentions,
                    allow_explicit_tags=allow_explicit_tags,
                    explicit_at_names=explicit_at_names,
                    fallback_plain_on_4xx=fallback_plain_on_4xx,
                )
            raise
        return ((result or {}).get("message") or {}).get("id")

    def list_chats(self, limit=30):
        limit = min(50, max(1, int(limit or 30)))
        chat_ids = []
        raw_by_id = {}
        feed_fn = getattr(self.client, "feed_chats", None)
        if callable(feed_fn):
            try:
                since = int(time.time()) - 30 * 86400
                for cid in feed_fn(since, max_pages=3) or ():
                    norm = identifier(cid)
                    if norm and norm not in raw_by_id:
                        raw_by_id[norm] = {}
                        chat_ids.append(norm)
                        if len(chat_ids) >= limit:
                            break
            except Exception as error:
                return {"status": "failed", "error": f"Could not list inbox chats: {error}"}
        else:
            for method_name in ("list_chats", "get_chats"):
                finder = getattr(self.client, method_name, None)
                if callable(finder):
                    try:
                        listed = finder() or []
                    except Exception as error:
                        return {"status": "failed", "error": f"Could not list chats: {error}"}
                    for entry in listed:
                        if not isinstance(entry, dict):
                            continue
                        norm = identifier(entry.get("chatId") or entry.get("chat_id") or entry.get("id"))
                        if norm and norm not in raw_by_id:
                            raw_by_id[norm] = entry
                            chat_ids.append(norm)
                            if len(chat_ids) >= limit:
                                break
                    break

        if not chat_ids:
            return {"status": "ok", "chats": []}

        # Batch fetch full chat metadata for names, types, and timestamps.
        if hasattr(self.client, "api"):
            for offset in range(0, len(chat_ids), 20):
                batch = chat_ids[offset:offset + 20]
                try:
                    resp = self.client.api("chats.PullChatsByIdsRequest", {"chatIds": batch}) or {}
                except Exception:
                    continue
                for cid, info in (resp.get("chats") or {}).items():
                    norm = identifier(cid)
                    if norm and isinstance(info, dict):
                        raw_by_id[norm] = info

        dm_partner_ids = {}
        for cid in chat_ids:
            info = raw_by_id.get(cid) or {}
            name = " ".join(str(info.get("name") or "").split())[:80]
            raw_type = info.get("type")
            is_dm = raw_type in (1, "P2P", "dm", "p2p") or info.get("chatType") == 1
            if is_dm and not name:
                partner = identifier(info.get("p2pChatterId") or info.get("chatterId"))
                if not partner:
                    candidates = info.get("chatterIds") or info.get("userIds") or ()
                    other = [identifier(x) for x in candidates if identifier(x) and identifier(x) != self.owner]
                    if other:
                        partner = other[0]
                    elif candidates:
                        partner = identifier(candidates[0])
                if partner:
                    dm_partner_ids[cid] = partner

        chatter_names = {}
        if dm_partner_ids and hasattr(self.client, "api"):
            unique_partners = list(dict.fromkeys(dm_partner_ids.values()))
            for offset in range(0, len(unique_partners), 20):
                batch = unique_partners[offset:offset + 20]
                try:
                    resp = self.client.api("chatters.PullChattersByIdsRequest", {"chatterIds": batch}) or {}
                except Exception:
                    continue
                for uid, chatter in (resp.get("chatters") or {}).items():
                    norm = identifier(uid)
                    if norm and isinstance(chatter, dict):
                        label = " ".join(str(
                            chatter.get("alias") or chatter.get("localizedName") or chatter.get("name") or chatter.get("enName") or ""
                        ).split())[:80]
                        if label:
                            chatter_names[norm] = label

        out = []
        for cid in chat_ids:
            info = raw_by_id.get(cid) or {}
            raw_type = info.get("type")
            if raw_type in (1, "P2P", "dm", "p2p") or info.get("chatType") == 1:
                chat_type = "dm"
            elif raw_type in (3, "TOPIC", "topic") or (self.decoders is not None and self.decoders.is_thread_chat(info)):
                chat_type = "topic"
            else:
                chat_type = "group"
            name = " ".join(str(info.get("name") or "").split())[:80]
            if not name and cid in dm_partner_ids:
                name = chatter_names.get(dm_partner_ids[cid], "")
            if name:
                self.remember_chat_name(cid, {"name": name})
            elif self.cached_chat_name(cid):
                name = self.cached_chat_name(cid)
            updated_at = _normalize_unix_seconds(info.get("updateTime") or info.get("lastMessageTime") or info.get("createTime"))
            item = {"chatId": cid, "chatType": chat_type}
            if name:
                item["name"] = name
            if updated_at:
                item["updatedAt"] = updated_at
            out.append(item)
        return {"status": "ok", "chats": out}

    def search_entities(self, query, limit=20):
        query = str(query or "").strip()
        if not query:
            return {"status": "failed", "error": "Search query is required"}
        limit = min(50, max(1, int(limit or 20)))
        search_fn = getattr(self.client, "search", None)
        if not callable(search_fn):
            return {"status": "failed", "error": "Search is unavailable in this Larkx runtime"}
        try:
            raw_results = search_fn(query) or []
        except Exception as error:
            return {"status": "failed", "error": f"Search failed: {error}"}
        out = []
        seen = set()
        for entry in raw_results:
            if not isinstance(entry, dict):
                continue
            item_type = str(entry.get("type") or "").strip().lower()
            if item_type not in ("user", "group"):
                continue
            item_id = identifier(entry.get("id"))
            if not item_id or (item_type, item_id) in seen:
                continue
            seen.add((item_type, item_id))
            name = _strip_search_highlights(entry.get("title") or entry.get("name") or "", 120)
            summary = _strip_search_highlights(entry.get("summary") or "", 200)
            item = {"type": item_type, "id": item_id, "name": name or item_id}
            if summary:
                item["summary"] = summary
            out.append(item)
            if len(out) >= limit:
                break
        return {"status": "ok", "items": out}

    def send_outbound(self, req):
        chat = identifier(req.get("chat"))
        user = identifier(req.get("user"))
        if (not chat and not user) or (chat and user):
            return {"status": "failed", "error": "Provide exactly one of chat or user"}
        if not chat and user:
            create_chat = getattr(self.client, "create_chat", None)
            if not callable(create_chat):
                return {"status": "failed", "error": "Opening DM chats by user ID is unavailable in this Larkx runtime"}
            try:
                chat = identifier(create_chat(user))
            except Exception as error:
                return {"status": "failed", "error": f"Could not open DM chat for user {user}: {error}"}
            if not chat:
                return {"status": "failed", "error": f"Could not resolve DM chat for user {user}"}

        reply_to = identifier(req.get("replyTo"))
        in_thread = bool(req.get("inThread"))
        if in_thread and not reply_to:
            return {"status": "failed", "error": "inThread requires replyTo"}
        thread, root_id, parent_id = "", "", ""
        if reply_to:
            try:
                target_raw = self.raw([reply_to]).get(reply_to)
            except Exception as error:
                return {"status": "failed", "error": f"Could not verify reply target {reply_to}: {error}"}
            if not target_raw or not self.visible(target_raw, chat):
                return {"status": "failed", "error": "Reply target message was not found in the specified chat"}
            mode = target_raw.get("threadMessageType", 0)
            existing_thread = identifier(target_raw.get("threadId"))
            if mode in (2, "THREAD_REPLY_MESSAGE") and existing_thread:
                thread = existing_thread
                root_id = existing_thread
                parent_id = reply_to
            elif mode in (1, "THREAD_ROOT_MESSAGE"):
                thread = reply_to
                root_id = reply_to
                parent_id = reply_to
            elif in_thread:
                thread = reply_to
                root_id = reply_to
                parent_id = reply_to
            else:
                root_id = identifier(target_raw.get("rootId")) or reply_to
                parent_id = reply_to

        mentions = _normalize_mentions(req.get("mentions"))
        text, blocks, use_markdown = prepare_reply(req.get("text", ""), req.get("signature", ""))
        if not text:
            return {"status": "failed", "error": "Message text is empty"}

        try:
            if self.compose is None:  # Explicitly provided lark-twin environment.
                payload = ({"kind": "markdown", "text": render_normalized_markdown(blocks)}
                           if use_markdown else {"kind": "text", "text": text})
                answer = self.client.send_message(payload, chat, root_id=root_id or None,
                                                  parent_id=parent_id or None, in_thread=bool(thread), fallback=False)
            else:
                thread_chat = False
                if thread:
                    info = self.client.get_chat_info(chat)
                    if not info or not (info.get("chatMode") or info.get("type")):
                        return {"status": "failed", "error": "Could not inspect target chat mode"}
                    thread_chat = self.decoders.is_thread_chat(info)
                if use_markdown:
                    answer = self._send_managed_markdown(chat, parent_id, root_id, thread, thread_chat, text, blocks, mentions=mentions)
                else:
                    answer = self._send_managed_text(chat, parent_id, root_id, thread, thread_chat, text, mentions=mentions)
        except Exception as error:
            status = getattr(getattr(error, "response", None), "status_code", 0)
            if 400 <= status < 500:
                return {"status": "failed", "error": str(error)}
            return {"status": "unknown", "error": str(error)}

        remote_id = identifier(answer)
        if remote_id and self.archive is not None:
            self.archive.record_sent(remote_id)
        if remote_id:
            return {"status": "ok", "remoteId": remote_id, "chat": chat}
        return {"status": "unknown", "chat": chat}

    def handle(self, req):
        method = req["method"]
        if method == "configure_archive":
            if self.archive is not None:
                self.archive.configure(req.get("archive") or {}, persist=True)
            return {"status": "ok"}
        if method == "clear_archive":
            if self.archive is None:
                return {"status": "failed"}
            self.archive.clear()
            return {"status": "ok"}
        if method == "chats":
            return self.list_chats(req.get("limit"))
        if method == "search":
            return self.search_entities(req.get("query"), req.get("limit"))
        if method == "send":
            return self.send_outbound(req)
        chat, message = identifier(req.get("chat")), identifier(req.get("message"))
        if not chat or not message:
            return {"status": "failed"}
        if method == "react":
            return self.react(chat, message, req["reaction"])
        if method == "context":
            limit = min(50, max(0, int(req.get("limit") or 0)))
            cached = None
            with self.receipt_lock:
                entry = self.recent_contexts.pop((chat, message), None)
            if entry is not None and time.monotonic() - entry[0] <= 30:
                raw, origin = entry[1], entry[2]
                pos_field = "threadPosition" if origin["thread"] else "position"
                if limit == 0 or int(raw.get(pos_field) or 0) > 0:
                    cached = (raw, origin)
            raw, origin = cached if cached is not None else self.fetch_origin(chat, message)
            if not origin:
                return {"status": "failed"}
            text, attachments = self.context(raw, origin, limit, include_thread_media=bool(req.get("includeThreadMedia")))
            response = {"status": "ok", "text": text}
            if attachments:
                response["attachments"] = attachments
            return response
        raw, origin = self.fetch_origin(chat, message)
        if not origin:
            return {"status": "failed"}
        if method != "reply":
            return {"status": "failed"}
        thread = req.get("thread") or ""
        if ((origin["thread"] and origin["thread"] != thread)
                or (thread and thread not in (origin["thread"], message))):
            return {"status": "failed"}
        text, blocks, use_markdown, body_blocks = _prepare_reply_parts(req["text"], req.get("signature", ""))
        if not text:
            return {"status": "failed"}
        no_quote = bool(req.get("noQuote")) and not thread
        root_id = "" if no_quote else (thread or identifier(raw.get("rootId")) or message)
        parent_id = "" if no_quote else message
        explicit_mentions = _normalize_mentions(req.get("mentions"))
        mentions = explicit_mentions
        allow_explicit_tags = False
        explicit_at_names = {}
        auto_mentions = False
        if not mentions and self.compose is not None:
            with contextlib.suppress(Exception):
                mentions, allow_explicit_tags, explicit_at_names = self._resolve_reply_mentions(chat, raw, origin, body_blocks)
                auto_mentions = bool(mentions or allow_explicit_tags)
        try:
            if self.compose is None:  # Explicitly provided lark-twin environment.
                payload = ({"kind": "markdown", "text": _strip_explicit_at_tags(render_normalized_markdown(blocks))}
                           if use_markdown else {"kind": "text", "text": _strip_explicit_at_tags(text)})
                answer = self.client.send_message(payload, chat, root_id=root_id or None,
                                                  parent_id=parent_id or None, in_thread=bool(thread), fallback=False)
            else:
                thread_chat = False
                if thread:
                    info = self.client.get_chat_info(chat)
                    if not info or not (info.get("chatMode") or info.get("type")):
                        return {"status": "failed"}
                    thread_chat = self.decoders.is_thread_chat(info)
                if use_markdown:
                    answer = self._send_managed_markdown(
                        chat, parent_id, root_id, thread, thread_chat, text, blocks,
                        mentions=mentions,
                        allow_explicit_tags=allow_explicit_tags,
                        explicit_at_names=explicit_at_names,
                        fallback_plain_on_4xx=auto_mentions,
                    )
                else:
                    answer = self._send_managed_text(
                        chat, parent_id, root_id, thread, thread_chat, text,
                        mentions=mentions,
                        allow_explicit_tags=allow_explicit_tags,
                        explicit_at_names=explicit_at_names,
                        fallback_plain_on_4xx=auto_mentions,
                    )
        except Exception:
            return {"status": "unknown"}
        remote_id = identifier(answer)
        if remote_id and self.archive is not None:
            self.archive.record_sent(remote_id)
        return {"status": "ok", "remoteId": remote_id} if remote_id else {"status": "unknown"}


output_lock = threading.Lock()


def emit(**fields):
    with output_lock:
        print(json.dumps(fields, ensure_ascii=False, separators=(",", ":")), flush=True)


def commands(channel, on_eof=None):
    def respond(request):
        try:
            result = channel.handle(request)
        except Exception:
            result = {"status": "failed"}
        emit(id=request["id"], **result)

    try:
        with ThreadPoolExecutor(max_workers=4) as reads, ThreadPoolExecutor(max_workers=2) as reactions, ThreadPoolExecutor(max_workers=1) as sends:
            for line in sys.stdin:
                line = line.strip()
                if not line:
                    continue
                try:
                    req = json.loads(line)
                except Exception:
                    continue
                if not isinstance(req, dict):
                    continue
                executor = {
                    "context": reads,
                    "configure_archive": reads,
                    "clear_archive": reads,
                    "chats": reads,
                    "search": reads,
                    "react": reactions,
                }.get(req.get("method"), sends)
                executor.submit(respond, req)
    finally:
        if on_eof is not None:
            on_eof()


def _load_archive_module():
    path = Path(__file__).resolve().with_name("archive.py")
    if not path.is_file():
        return None
    spec = importlib.util.spec_from_file_location("larkx_archive", str(path))
    if spec is None or spec.loader is None:
        return None
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


async def listen(channel, region, expired, on_loop_ready=None):
    ever_opened = False
    bg_tasks = set()

    if on_loop_ready is not None:
        if not on_loop_ready(asyncio.get_running_loop(), asyncio.current_task()):
            return

    def on_open():
        nonlocal ever_opened
        emit(event="online", account=channel.owner, region=region)
        if channel.archive is not None:
            channel.archive.schedule_backfill()
        if ever_opened:
            try:
                loop = asyncio.get_running_loop()
                task = loop.create_task(channel.catch_up_recent())
                bg_tasks.add(task)
                task.add_done_callback(bg_tasks.discard)
            except RuntimeError:
                pass
        ever_opened = True

    try:
        while True:
            try:
                await channel.client.connect_websocket(channel.incoming, on_open)
            except expired:
                emit(event="expired")
                return
            except asyncio.CancelledError:
                raise
            except Exception:
                pass
            emit(event="connecting")
            await asyncio.sleep(5)
    finally:
        for task in list(bg_tasks):
            task.cancel()
        if bg_tasks:
            await asyncio.gather(*bg_tasks, return_exceptions=True)


def main():
    os.umask(0o077)
    home = Path(os.environ["LEVER_CHANNEL_HOME"])
    os.environ.update(LARKX_HOME=str(home), LARKX_NO_DOTENV="1", PYTHON_DOTENV_DISABLED="1")
    try:
        from larkx import AuthExpired, LarkAuth, LarkClient, QrLogin
        if importlib.util.find_spec("larkx.protocol") is None:
            from larkx.proto import compose, decoders, gateway
            from larkx.region import get_region
        else:
            from larkx.protocol import get_region
            from larkx.protocol.proto import decoders, gateway
            compose = None
        from loguru import logger
    except ImportError:
        emit(event="dependency")
        return
    logger.remove()
    action, region = sys.argv[1:]
    auth = LarkAuth(path=home / "credentials.json")
    try:
        if action == "login":
            login = QrLogin(get_region(region))
            emit(event="qr", qr=login.qr_content)
            if not login.wait(timeout=120)[0]:
                emit(event="expired")
                return
            login.finish(auth)
        if not auth.cookies or auth.region.name != region:
            emit(event="signedOut")
            return
        client = LarkClient(auth)
        owner = identifier(auth.user_id)
        if not owner:
            emit(event="expired")
            return
        install_gateway_http(client, gateway)
        cache_chat_info(client)
        install_full_push_decoder(decoders, gateway)
        archive = None
        archive_dir = os.environ.get("LEVER_CHANNEL_ARCHIVE", "").strip()
        if archive_dir:
            archive_mod = _load_archive_module()
            if archive_mod is not None:
                archive = archive_mod.MessageArchive(
                    archive_dir,
                    client,
                    owner,
                    decoders,
                    region=region,
                )
        channel = Channel(client, owner, decoders, compose, gateway=gateway, media_dir=home / "media", archive=archive)
        if archive is not None:
            archive.chat_name_lookup = channel.remember_chat_name
            install_reaction_push_hook(client, decoders, gateway, archive)
        listen_lock = threading.Lock()
        listen_state = {"loop": None, "task": None, "eof": False}

        def register_listen(loop, task):
            with listen_lock:
                if listen_state["eof"]:
                    return False
                listen_state["loop"] = loop
                listen_state["task"] = task
                return True

        def stop_on_stdin_eof():
            with listen_lock:
                listen_state["eof"] = True
                loop = listen_state["loop"]
                task = listen_state["task"]
            if loop is not None and task is not None:
                with contextlib.suppress(RuntimeError):
                    loop.call_soon_threadsafe(task.cancel)

        threading.Thread(target=commands, args=(channel, stop_on_stdin_eof), daemon=True).start()
        try:
            with contextlib.suppress(asyncio.CancelledError):
                asyncio.run(listen(channel, region, AuthExpired, on_loop_ready=register_listen))
        finally:
            if archive is not None:
                archive.close()
    except AuthExpired:
        emit(event="expired")


if __name__ == "__main__":
    with contextlib.suppress(BrokenPipeError):
        main()
