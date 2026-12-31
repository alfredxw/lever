"""High-signal local message archive for Lever's built-in Larkx plugin.

Stores only user-relevant conversations (@mentions, DMs, owner messages/replies,
participated threads, and explicitly watched chats) plus bounded surrounding
context in an isolated SQLite database (WAL mode, 0600 permissions) outside the
credential directory.
"""

from collections import OrderedDict
import copy
from dataclasses import dataclass, field
import json
import os
from pathlib import Path
import queue
import re
import sqlite3
import threading
import time

ARCHIVE_DB_NAME = "archive.db"
ARCHIVE_CONFIG_NAME = "archive-config.json"
DEFAULT_RETENTION_DAYS = 30
MAX_RETENTION_DAYS = 365
DEFAULT_CONTEXT_BEFORE = 12
DEFAULT_CONTEXT_AFTER = 6
MAX_CONTEXT_WINDOW = 50
WATCHED_THREAD_TTL_SECONDS = 14 * 24 * 3600
PRUNE_INTERVAL_SECONDS = 3600
BACKFILL_WINDOW_SECONDS = 72 * 3600
BACKFILL_MIN_INTERVAL_SECONDS = 120
BACKFILL_MAX_CHATS = 40
BACKFILL_MAX_THREADS = 20
BACKFILL_MAX_POSITIONS = 30
BACKFILL_REACTION_WINDOW_SECONDS = 14 * 24 * 3600
BACKFILL_MAX_REACTION_MESSAGES = 200
REACTION_PULL_BATCH_SIZE = 50
REACTION_REFRESH_INTERVAL_SECONDS = 300
REACTION_REFRESH_WINDOW_SECONDS = 72 * 3600
REACTION_REFRESH_MAX_MESSAGES = 50
MAX_REACTION_USERS_PER_SUMMARY = 8
MAX_REACTION_NAME_LOOKUPS = 40
MAX_MESSAGE_TEXT_CHARS = 8000
MAX_LINKS_PER_MESSAGE = 24
MAX_QUEUE_SIZE = 512
SENT_ID_TTL_SECONDS = 7 * 24 * 3600
NAME_CACHE_TTL_SECONDS = 3600
NAME_CACHE_MAX = 1024

URL_RE = re.compile(r"https?://[^\s<>()\[\]\"'`]+", re.IGNORECASE)
ID_RE = re.compile(r"^[1-9][0-9]{0,30}$")

# Common Feishu protobuf message types (fallback safe for unknown types).
MSG_TYPE_POST = 2
MSG_TYPE_FILE = 3
MSG_TYPE_TEXT = 4
MSG_TYPE_IMAGE = 5
MSG_TYPE_SYSTEM = 6
MSG_TYPE_AUDIO = 7
MSG_TYPE_EMAIL = 8
MSG_TYPE_SHARE_GROUP = 9
MSG_TYPE_STICKER = 10
MSG_TYPE_MERGE_FORWARD = 11
MSG_TYPE_CALENDAR = 12
MSG_TYPE_CARD = 14
MSG_TYPE_MEDIA = 15
MSG_TYPE_SHARE_CALENDAR = 16
MSG_TYPE_GENERAL_CALENDAR = 17
MSG_TYPE_SHARE_USER = 18
MSG_TYPE_VIDEO_CHAT = 20
MSG_TYPE_LOCATION = 22
MSG_TYPE_TODO = 25
MSG_TYPE_FOLDER = 26

SCHEMA_SQL = """
CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
    msg_id TEXT PRIMARY KEY,
    chat_id TEXT NOT NULL,
    chat_name TEXT NOT NULL DEFAULT '',
    chat_type TEXT NOT NULL DEFAULT 'group',
    thread_key TEXT NOT NULL,
    thread_id TEXT NOT NULL DEFAULT '',
    parent_id TEXT NOT NULL DEFAULT '',
    position INTEGER NOT NULL DEFAULT 0,
    sender_id TEXT NOT NULL DEFAULT '',
    sender_name TEXT NOT NULL DEFAULT '',
    from_bot INTEGER NOT NULL DEFAULT 0,
    is_mine INTEGER NOT NULL DEFAULT 0,
    is_at_me INTEGER NOT NULL DEFAULT 0,
    is_at_all INTEGER NOT NULL DEFAULT 0,
    msg_type INTEGER NOT NULL DEFAULT 0,
    text TEXT NOT NULL DEFAULT '',
    links_json TEXT NOT NULL DEFAULT '[]',
    app_link TEXT NOT NULL DEFAULT '',
    trigger_reason TEXT NOT NULL DEFAULT '',
    is_context_only INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    captured_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_messages_thread_time ON messages(thread_key, created_at, msg_id);
CREATE INDEX IF NOT EXISTS idx_messages_chat_pos ON messages(chat_id, position);
CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at);

CREATE TABLE IF NOT EXISTS threads (
    thread_key TEXT PRIMARY KEY,
    chat_id TEXT NOT NULL,
    chat_name TEXT NOT NULL DEFAULT '',
    chat_type TEXT NOT NULL DEFAULT 'group',
    thread_id TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    triggers TEXT NOT NULL DEFAULT '',
    participants_json TEXT NOT NULL DEFAULT '[]',
    message_count INTEGER NOT NULL DEFAULT 0,
    signal_count INTEGER NOT NULL DEFAULT 0,
    first_msg_at INTEGER NOT NULL DEFAULT 0,
    last_msg_at INTEGER NOT NULL DEFAULT 0,
    last_msg_id TEXT NOT NULL DEFAULT '',
    last_signal_at INTEGER NOT NULL DEFAULT 0,
    last_signal_id TEXT NOT NULL DEFAULT '',
    last_sender_id TEXT NOT NULL DEFAULT '',
    last_sender_name TEXT NOT NULL DEFAULT '',
    last_sender_is_me INTEGER NOT NULL DEFAULT 0,
    last_preview TEXT NOT NULL DEFAULT '',
    my_last_reply_at INTEGER NOT NULL DEFAULT 0,
    other_last_msg_at INTEGER NOT NULL DEFAULT 0,
    my_last_reaction_at INTEGER NOT NULL DEFAULT 0,
    other_last_reaction_at INTEGER NOT NULL DEFAULT 0,
    my_acked_latest_other INTEGER NOT NULL DEFAULT 0,
    other_acked_latest_mine INTEGER NOT NULL DEFAULT 0,
    last_reaction_at INTEGER NOT NULL DEFAULT 0,
    last_reactions_json TEXT NOT NULL DEFAULT '[]',
    app_link TEXT NOT NULL DEFAULT '',
    updated_seq INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_threads_last_msg ON threads(last_msg_at DESC);
CREATE INDEX IF NOT EXISTS idx_threads_seq ON threads(updated_seq);
CREATE INDEX IF NOT EXISTS idx_threads_chat ON threads(chat_id);

CREATE TABLE IF NOT EXISTS message_reactions (
    msg_id TEXT NOT NULL,
    reaction_type TEXT NOT NULL,
    user_id TEXT NOT NULL,
    user_name TEXT NOT NULL DEFAULT '',
    is_mine INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (msg_id, reaction_type, user_id)
);
CREATE INDEX IF NOT EXISTS idx_message_reactions_msg ON message_reactions(msg_id);

CREATE TABLE IF NOT EXISTS watched_threads (
    chat_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (chat_id, thread_id)
);
CREATE INDEX IF NOT EXISTS idx_watched_expires ON watched_threads(expires_at);

CREATE TABLE IF NOT EXISTS sent_messages (
    msg_id TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL DEFAULT 0
);
"""


def _norm_id(value):
    text = str(value or "").strip()
    return text if ID_RE.match(text) else ""


def _clamp_int(value, default, minimum, maximum):
    if value is None or value == "":
        return default
    try:
        num = int(value)
    except (TypeError, ValueError):
        return default
    return max(minimum, min(maximum, num))


def _clean_id_set(values):
    out = set()
    if isinstance(values, (list, tuple, set)):
        for item in values:
            cid = _norm_id(item)
            if cid:
                out.add(cid)
    return frozenset(out)


def _clean_label(value, maximum=80):
    if not isinstance(value, str):
        return ""
    text = " ".join(value.replace("\x00", "").split())
    return text[:maximum]


def _clean_reaction_type(value):
    if not isinstance(value, str):
        return ""
    text = value.replace("\x00", "").strip()
    return text[:64]


def _normalize_ts(value):
    try:
        ts = int(value or 0)
    except (TypeError, ValueError):
        return 0
    if ts <= 0:
        return 0
    if ts >= 10**15:
        ts //= 10**9
    elif ts >= 10**12:
        ts //= 10**3
    return ts


def _extract_reactions_from_message_reaction(mr, owner_id):
    """Extract normalized (reaction_type, user_id, is_mine, updated_at) rows from entities.MessageReaction dict."""
    if not isinstance(mr, dict):
        return []
    mr_ts = _normalize_ts(mr.get("nanoUpdateTime")) or _normalize_ts(mr.get("updateTime"))
    rows = []
    seen = set()
    for item in mr.get("reactions") or ():
        if not isinstance(item, dict):
            continue
        rtype = _clean_reaction_type(item.get("type") or item.get("reactionType") or "")
        if not rtype:
            continue
        r_ts = _normalize_ts(item.get("nanoUpdateTime")) or mr_ts
        nano_map = item.get("nanoUpdateTimes") if isinstance(item.get("nanoUpdateTimes"), dict) else {}
        # Note: Feishu protobuf spells this field "udpateTimes".
        upd_map = item.get("udpateTimes") if isinstance(item.get("udpateTimes"), dict) else {}
        if not upd_map and isinstance(item.get("updateTimes"), dict):
            upd_map = item.get("updateTimes")
        ordered_users = []
        for source in (item.get("userIds"), item.get("chatterIds"), list(nano_map.keys()), list(upd_map.keys())):
            if isinstance(source, (list, tuple)):
                for raw_uid in source:
                    uid = _norm_id(raw_uid)
                    if uid and uid not in ordered_users:
                        ordered_users.append(uid)
        for uid in ordered_users:
            key = (rtype, uid)
            if key in seen:
                continue
            seen.add(key)
            user_ts = _normalize_ts(nano_map.get(uid)) or _normalize_ts(upd_map.get(uid)) or r_ts
            rows.append((rtype, uid, int(uid == owner_id), user_ts))
    return rows


def _is_reaction_pull_response(resp):
    """Return True when client.api returned a real PullReactionsResponse (including empty {})."""
    if not isinstance(resp, dict):
        return False
    if "messageReactions" in resp or "selfReactionStatus" in resp:
        return True
    return len(resp) == 0


def _preview(value, maximum=140):
    text = " ".join(str(value or "").replace("\x00", "").split())
    if len(text) <= maximum:
        return text
    return text[: maximum - 1].rstrip() + "…"


def _trim_url(url):
    while url and url[-1] in ".,;:!?\"'，。；：！？）》】":
        url = url[:-1]
    while url.endswith(")") and url.count(")") > url.count("("):
        url = url[:-1]
    return url


def extract_urls(text, extra=None):
    seen = set()
    urls = []

    def add(candidate):
        if not isinstance(candidate, str):
            return
        candidate = _trim_url(candidate.strip())
        if not candidate.startswith(("http://", "https://")):
            return
        if candidate not in seen and len(urls) < MAX_LINKS_PER_MESSAGE:
            seen.add(candidate)
            urls.append(candidate)

    for match in URL_RE.findall(str(text or "")):
        add(match)
    if extra:
        for candidate in extra:
            add(candidate)
    return urls


def _collect_nested_text(node, parts, links, depth=0):
    if depth > 8 or len(parts) >= 80:
        return
    if isinstance(node, str):
        stripped = node.strip()
        if not stripped:
            return
        if stripped.startswith(("http://", "https://")) and " " not in stripped:
            links.append(stripped)
            return
        if stripped.startswith(("{", "[")) and len(stripped) > 2:
            try:
                parsed = json.loads(stripped)
            except Exception:
                parsed = None
            if isinstance(parsed, (dict, list)):
                _collect_nested_text(parsed, parts, links, depth + 1)
                return
        parts.append(stripped)
        return
    if isinstance(node, list):
        for item in node:
            _collect_nested_text(item, parts, links, depth + 1)
        return
    if isinstance(node, dict):
        for key in ("url", "href", "link", "pc_url", "android_url", "ios_url", "appLink", "app_link"):
            val = node.get(key)
            if isinstance(val, str) and val.startswith(("http://", "https://")):
                links.append(val)
        for key in ("title", "header", "subtitle", "text", "content", "plain_text", "markdown", "summary", "fileName", "file_name", "name", "elements", "body", "fields", "columns", "card_content", "cardContent", "cardJson", "card_json", "rawContent", "raw_content", "i18n_content", "zh_cn", "en_us"):
            if key in node:
                _collect_nested_text(node[key], parts, links, depth + 1)


def extract_message_content(decoded, raw, decoders):
    """Extract normalized readable text and URLs across text, post, image, file, and card messages."""
    msg_type = int(decoded.get("msg_type") or raw.get("type") or 0)
    data = decoded.get("content_data")
    extra_links = []
    text = ""

    if msg_type == MSG_TYPE_POST and isinstance(data, dict):
        rich = data.get("richText") or {}
        body = ""
        extractor = getattr(decoders, "extract_rich_text", None)
        if callable(extractor):
            try:
                body = extractor(rich) or ""
            except Exception:
                body = ""
        if not body:
            body = str(data.get("text") or "")
        text = "\n".join(filter(None, [str(data.get("title") or "").strip(), body.strip()])).strip()
        if isinstance(rich, dict):
            _collect_nested_text(rich.get("elements") or {}, [], extra_links)
    elif msg_type == MSG_TYPE_TEXT:
        text = str(decoded.get("content") or "").strip()
        if not text and isinstance(data, dict):
            text = str(data.get("text") or "").strip()
    elif msg_type == MSG_TYPE_IMAGE:
        text = str(decoded.get("content") or "").strip() or "[图片]"
    elif msg_type == MSG_TYPE_FILE:
        name = ""
        if isinstance(data, dict):
            name = _clean_label(data.get("name") or data.get("fileName") or data.get("title") or "", 120)
        text = f"[文件: {name}]" if name else (str(decoded.get("content") or "").strip() or "[文件]")
    elif msg_type == MSG_TYPE_AUDIO:
        text = str(decoded.get("content") or "").strip() or "[语音]"
    elif msg_type == MSG_TYPE_MEDIA:
        text = str(decoded.get("content") or "").strip() or "[视频]"
    elif msg_type == MSG_TYPE_STICKER:
        text = "[表情]"
    elif msg_type == MSG_TYPE_SYSTEM:
        return "", []
    else:
        base = str(decoded.get("content") or "").strip()
        parts = []
        if base and not base.startswith(("{", "[")):
            parts.append(base)
        elif base:
            _collect_nested_text(base, parts, extra_links)
        if isinstance(data, dict):
            _collect_nested_text(data, parts, extra_links)
        elif isinstance(raw.get("content"), (dict, str)):
            _collect_nested_text(raw.get("content"), parts, extra_links)
        deduped = []
        seen_parts = set()
        for p in parts:
            compact = " ".join(p.split())
            if compact and compact not in seen_parts:
                seen_parts.add(compact)
                deduped.append(compact)
        if deduped:
            prefix = "[卡片] " if msg_type == MSG_TYPE_CARD else ""
            text = prefix + "\n".join(deduped)
        elif msg_type == MSG_TYPE_CARD:
            text = "[卡片]"
        elif msg_type == MSG_TYPE_MERGE_FORWARD:
            text = "[合并转发]"
        elif msg_type == MSG_TYPE_TODO:
            text = "[待办]"

    text = text.replace("\x00", "").strip()
    if len(text) > MAX_MESSAGE_TEXT_CHARS:
        text = text[: MAX_MESSAGE_TEXT_CHARS - 1].rstrip() + "…"
    links = extract_urls(text, extra_links)
    return text, links


def detect_mentions(raw, decoded, owner_id, pushed_at_me=False):
    """Return (is_at_me, is_at_all) using structured protobuf/dict fields."""
    is_at_me = bool(pushed_at_me or decoded.get("at_me") or raw.get("isAtMe"))
    is_at_all = bool(decoded.get("at_all") or raw.get("isAtAll"))
    if _norm_id(raw.get("atOutChatterIds")) == owner_id:
        is_at_me = True

    def inspect_list(items):
        nonlocal is_at_me, is_at_all
        if isinstance(items, dict):
            items = list(items.values())
        if not isinstance(items, (list, tuple)):
            return
        for entry in items:
            if isinstance(entry, str):
                if entry == owner_id:
                    is_at_me = True
                elif entry.lower() in ("all", "at_all", "everyone"):
                    is_at_all = True
            elif isinstance(entry, dict):
                uid = str(entry.get("userId") or entry.get("user_id") or entry.get("id") or "")
                if uid == owner_id:
                    is_at_me = True
                if entry.get("isAll") or entry.get("is_all") or uid.lower() in ("all", "at_all"):
                    is_at_all = True
                content_name = str(entry.get("content") or entry.get("name") or "").strip().lower()
                if content_name in ("@all", "@所有人", "所有人", "all"):
                    is_at_all = True

    for key in ("atChatterIds", "at_chatter_ids", "atUserIds", "mentions", "atUsers"):
        inspect_list(raw.get(key))
        inspect_list(decoded.get(key))

    data = decoded.get("content_data")
    if isinstance(data, dict):
        rich = data.get("richText")
        if isinstance(rich, dict):
            at_ids = rich.get("atIds") or rich.get("at_ids")
            elements = rich.get("elements") or {}
            if isinstance(at_ids, (list, tuple)):
                for elem_id in at_ids:
                    elem = elements.get(str(elem_id)) if isinstance(elements, dict) else None
                    if isinstance(elem, dict):
                        prop = elem.get("property") or {}
                        if isinstance(prop, dict):
                            inspect_list([prop])
            if isinstance(elements, dict):
                for elem in elements.values():
                    if isinstance(elem, dict) and elem.get("tag") in (5, "AT", "at"):
                        prop = elem.get("property")
                        if isinstance(prop, dict):
                            inspect_list([prop])
    return is_at_me, is_at_all


@dataclass(frozen=True)
class ArchiveConfig:
    enabled: bool = False
    mentions: bool = True
    include_all: bool = False
    direct_messages: bool = True
    my_replies: bool = True
    watched_chats: frozenset = field(default_factory=frozenset)
    excluded_chats: frozenset = field(default_factory=frozenset)
    retention_days: int = DEFAULT_RETENTION_DAYS
    context_before: int = DEFAULT_CONTEXT_BEFORE
    context_after: int = DEFAULT_CONTEXT_AFTER

    @classmethod
    def from_dict(cls, data):
        if not isinstance(data, dict):
            return cls()
        return cls(
            enabled=bool(data.get("enabled", False)),
            mentions=bool(data.get("mentions", True)),
            include_all=bool(data.get("includeAll", False)),
            direct_messages=bool(data.get("directMessages", True)),
            my_replies=bool(data.get("myReplies", True)),
            watched_chats=_clean_id_set(data.get("watchedChats")),
            excluded_chats=_clean_id_set(data.get("excludedChats")),
            retention_days=_clamp_int(data.get("retentionDays"), DEFAULT_RETENTION_DAYS, 1, MAX_RETENTION_DAYS),
            context_before=_clamp_int(data.get("contextBefore"), DEFAULT_CONTEXT_BEFORE, 0, MAX_CONTEXT_WINDOW),
            context_after=_clamp_int(data.get("contextAfter"), DEFAULT_CONTEXT_AFTER, 0, MAX_CONTEXT_WINDOW),
        )

    def to_dict(self):
        return {
            "enabled": self.enabled,
            "mentions": self.mentions,
            "includeAll": self.include_all,
            "directMessages": self.direct_messages,
            "myReplies": self.my_replies,
            "watchedChats": sorted(self.watched_chats),
            "excludedChats": sorted(self.excluded_chats),
            "retentionDays": self.retention_days,
            "contextBefore": self.context_before,
            "contextAfter": self.context_after,
        }


def _merge_csv(existing, additions):
    items = []
    seen = set()
    for part in str(existing or "").split(","):
        p = part.strip()
        if p and p not in seen:
            seen.add(p)
            items.append(p)
    for part in additions:
        p = str(part or "").strip()
        if p and p not in seen:
            seen.add(p)
            items.append(p)
    return ",".join(items)


def _visible_message(raw, chat):
    return (
        str(raw.get("chatId") or raw.get("channelId") or "") == chat
        and raw.get("status", 1) in (1, "NORMAL", 3, "MODIFIED")
        and not raw.get("isRemoved")
    )


def _chat_type_label(raw_kind, thread_chat=False):
    if raw_kind == 1:
        return "dm"
    if raw_kind == 3 or thread_chat:
        return "topic"
    return "group"


def _thread_key_for(chat_id, chat_type, thread_id):
    if thread_id:
        return f"thread:{chat_id}:{thread_id}"
    if chat_type == "dm":
        return f"dm:{chat_id}"
    return f"chat:{chat_id}"


def _message_position(raw, thread_id):
    if thread_id:
        val = raw.get("threadPosition")
        if val is None or val == "":
            return -1
        try:
            return int(val)
        except (TypeError, ValueError):
            return -1
    try:
        return int(raw.get("position") or 0)
    except (TypeError, ValueError):
        return 0


def _is_missing_thread_error(err):
    resp = getattr(err, "response", None)
    status = getattr(resp, "status_code", 0)
    if status in (404, 410):
        return True
    chunks = [str(err)]
    if resp is not None:
        content = getattr(resp, "content", None)
        if isinstance(content, (bytes, bytearray)) and content:
            chunks.append(content.decode("utf-8", errors="ignore"))
        else:
            text = getattr(resp, "text", None)
            if isinstance(text, str) and text:
                chunks.append(text)
    combined = " ".join(chunks).lower()
    return any(
        marker in combined
        for marker in ("failed to find thread", "get empty thread", "thread not found", "thread_not_found")
    )


def _build_app_link(domain, chat_info, raw):
    if not domain:
        return ""
    open_chat = ""
    if isinstance(chat_info, dict):
        open_chat = str(chat_info.get("openChatId") or chat_info.get("open_chat_id") or "").strip()
    if not open_chat:
        open_chat = str(raw.get("openChatId") or raw.get("open_chat_id") or "").strip()
    if open_chat.startswith("oc_"):
        return f"https://applink.{domain}/client/chat/open?openChatId={open_chat}"
    return ""


class MessageArchive:
    """Asynchronous high-signal SQLite message archive owned by the Larkx bridge."""

    def __init__(self, archive_dir, client, owner, decoders, region="feishu",
                 chat_name_lookup=None, clock=time.time, start_worker=True):
        self.dir = Path(archive_dir)
        self.dir.mkdir(parents=True, exist_ok=True)
        try:
            os.chmod(self.dir, 0o700)
        except OSError:
            pass
        self.db_path = self.dir / ARCHIVE_DB_NAME
        self.config_path = self.dir / ARCHIVE_CONFIG_NAME
        self.client = client
        self.owner = str(owner)
        self.decoders = decoders
        self.domain = "larksuite.com" if region == "lark" else "feishu.cn"
        self.chat_name_lookup = chat_name_lookup
        self.clock = clock

        self._config_lock = threading.Lock()
        self._config = self._load_config()
        self._db_lock = threading.Lock()
        self._conn = None
        self._name_cache = OrderedDict()
        self._chat_info_cache = OrderedDict()
        self._sent_ids = OrderedDict()
        self._last_prune = 0.0
        self._last_reaction_refresh = 0.0
        self._backfill_scheduled = False
        self._closed = False
        self._queue = queue.Queue(maxsize=MAX_QUEUE_SIZE)
        self._worker = None
        if start_worker:
            self._worker = threading.Thread(target=self._run_worker, name="larkx-archive", daemon=True)
            self._worker.start()

    @property
    def config(self):
        with self._config_lock:
            return self._config

    def _load_config(self):
        try:
            raw = json.loads(self.config_path.read_text(encoding="utf-8"))
        except Exception:
            return ArchiveConfig()
        return ArchiveConfig.from_dict(raw)

    def _save_config(self, cfg):
        tmp = self.dir / f".{ARCHIVE_CONFIG_NAME}.{os.getpid()}.tmp"
        data = json.dumps(cfg.to_dict(), ensure_ascii=False, separators=(",", ":"))
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        try:
            os.write(fd, data.encode("utf-8"))
        finally:
            os.close(fd)
        os.replace(tmp, self.config_path)

    def configure(self, raw_config, persist=True):
        cfg = ArchiveConfig.from_dict(raw_config)
        with self._config_lock:
            self._config = cfg
        if persist:
            try:
                self._save_config(cfg)
            except OSError:
                pass
        if cfg.enabled and not self._closed:
            with self._db_lock:
                if self._closed:
                    return
                conn = self._ensure_db_locked()
                self._prune_locked(force=True)
                conn.commit()

    def _ensure_db_locked(self):
        if self._closed:
            raise RuntimeError("archive is closed")
        if self._conn is not None:
            return self._conn
        conn = sqlite3.connect(str(self.db_path), timeout=5.0, check_same_thread=False)
        conn.execute("PRAGMA journal_mode=WAL")
        conn.execute("PRAGMA synchronous=NORMAL")
        conn.execute("PRAGMA busy_timeout=3000")
        conn.executescript(SCHEMA_SQL)
        self._migrate_threads_reactions_locked(conn)
        self._migrate_watched_threads_locked(conn)
        conn.commit()
        try:
            os.chmod(self.db_path, 0o600)
        except OSError:
            pass
        self._conn = conn
        return conn

    def _migrate_threads_reactions_locked(self, conn):
        cols = {row[1] for row in conn.execute("PRAGMA table_info(threads)").fetchall()}
        additions = (
            ("my_last_reaction_at", "INTEGER NOT NULL DEFAULT 0"),
            ("other_last_reaction_at", "INTEGER NOT NULL DEFAULT 0"),
            ("my_acked_latest_other", "INTEGER NOT NULL DEFAULT 0"),
            ("other_acked_latest_mine", "INTEGER NOT NULL DEFAULT 0"),
            ("last_reaction_at", "INTEGER NOT NULL DEFAULT 0"),
            ("last_reactions_json", "TEXT NOT NULL DEFAULT '[]'"),
        )
        for name, ddl in additions:
            if name not in cols:
                conn.execute(f"ALTER TABLE threads ADD COLUMN {name} {ddl}")

    def _migrate_watched_threads_locked(self, conn):
        if conn.execute("SELECT 1 FROM meta WHERE key='watched_threads_migrated_v1'").fetchone():
            return
        # Older versions misclassified DM and normal-group quote-replies as threads.
        # Drop DM watches and normal-group watches that never recorded a positive threadPosition.
        conn.execute(
            """DELETE FROM watched_threads
               WHERE EXISTS (
                   SELECT 1 FROM threads t
                   WHERE t.chat_id = watched_threads.chat_id
                     AND t.thread_id = watched_threads.thread_id
                     AND t.chat_type = 'dm'
               )"""
        )
        conn.execute(
            """DELETE FROM watched_threads
               WHERE EXISTS (
                   SELECT 1 FROM threads t
                   WHERE t.chat_id = watched_threads.chat_id
                     AND t.thread_id = watched_threads.thread_id
                     AND t.chat_type = 'group'
               )
               AND COALESCE((
                   SELECT MAX(m.position) FROM messages m
                   WHERE m.chat_id = watched_threads.chat_id
                     AND m.thread_id = watched_threads.thread_id
               ), 0) <= 0"""
        )
        conn.execute("INSERT OR REPLACE INTO meta(key, value) VALUES('watched_threads_migrated_v1', '1')")

    def close(self):
        self._closed = True
        if self._worker is not None:
            try:
                self._queue.put_nowait(("stop", None))
            except queue.Full:
                pass
            self._worker.join(timeout=2.0)
        with self._db_lock:
            self._closed = True
            if self._conn is not None:
                try:
                    self._conn.close()
                except Exception:
                    pass
                self._conn = None

    def record_sent(self, msg_id):
        mid = _norm_id(msg_id)
        if not mid:
            return
        now = int(self.clock())
        with self._db_lock:
            self._sent_ids[mid] = now
            self._sent_ids.move_to_end(mid)
            while len(self._sent_ids) > 512:
                self._sent_ids.popitem(last=False)
            if self._conn is not None or self.db_path.exists():
                try:
                    conn = self._ensure_db_locked()
                    conn.execute("INSERT OR REPLACE INTO sent_messages(msg_id, created_at) VALUES(?, ?)", (mid, now))
                    conn.commit()
                except Exception:
                    pass

    def _is_sent_by_lever_locked(self, conn, msg_id):
        if msg_id in self._sent_ids:
            return True
        row = conn.execute("SELECT 1 FROM sent_messages WHERE msg_id=?", (msg_id,)).fetchone()
        return row is not None

    def clear(self):
        # Drain queued capture items first so cleared data does not immediately reappear.
        while True:
            try:
                kind, _ = self._queue.get_nowait()
            except queue.Empty:
                break
            else:
                self._queue.task_done()
                if kind == "backfill":
                    with self._config_lock:
                        self._backfill_scheduled = False
                elif kind == "stop":
                    try:
                        self._queue.put_nowait(("stop", None))
                    except queue.Full:
                        pass
                    raise RuntimeError("archive is stopping")
        with self._db_lock:
            if self._closed:
                raise RuntimeError("archive is closed")
            if self._conn is not None:
                # Roll back the entire clear on error and let the RPC report failure.
                with self._conn:
                    self._conn.execute("DELETE FROM message_reactions")
                    self._conn.execute("DELETE FROM messages")
                    self._conn.execute("DELETE FROM threads")
                    self._conn.execute("DELETE FROM watched_threads")
                    self._conn.execute("DELETE FROM meta WHERE key LIKE 'chat_after:%'")
                self._conn.execute("PRAGMA wal_checkpoint(TRUNCATE)")
            else:
                for suffix in ("", "-wal", "-shm"):
                    Path(str(self.db_path) + suffix).unlink(missing_ok=True)

    def enqueue_push(self, pushed):
        if self._closed or not self.config.enabled or not isinstance(pushed, dict):
            return
        raw = pushed.get("_raw")
        item = {
            "raw": copy.deepcopy(raw) if isinstance(raw, dict) else None,
            "chat_id": _norm_id(pushed.get("chat_id")),
            "msg_id": _norm_id(pushed.get("msg_id")),
            "at_me": bool(pushed.get("at_me")),
            "at_all": bool(pushed.get("at_all")),
            "from_id": _norm_id(pushed.get("from_id")),
            "sender_name": _clean_label(pushed.get("sender_name") or ""),
        }
        if not item["msg_id"] and not item["raw"]:
            return
        try:
            self._queue.put_nowait(("push", item))
        except queue.Full:
            # Never block the real-time command path.
            try:
                evicted_kind, _ = self._queue.get_nowait()
                self._queue.task_done()
                if evicted_kind == "backfill":
                    with self._config_lock:
                        self._backfill_scheduled = False
            except queue.Empty:
                pass
            try:
                self._queue.put_nowait(("push", item))
            except queue.Full:
                pass

    def _enqueue_item(self, kind, payload):
        if self._closed or not self.config.enabled:
            return
        try:
            self._queue.put_nowait((kind, payload))
        except queue.Full:
            try:
                evicted_kind, _ = self._queue.get_nowait()
                self._queue.task_done()
                if evicted_kind == "backfill":
                    with self._config_lock:
                        self._backfill_scheduled = False
            except queue.Empty:
                pass
            try:
                self._queue.put_nowait((kind, payload))
            except queue.Full:
                pass

    def enqueue_reaction_push(self, payload):
        if not isinstance(payload, dict):
            return
        self._enqueue_item("reaction_push", copy.deepcopy(payload))

    def enqueue_reaction_status(self, payload):
        if not isinstance(payload, dict):
            return
        self._enqueue_item("reaction_status", copy.deepcopy(payload))

    def schedule_backfill(self):
        if self._closed or not self.config.enabled:
            return
        with self._config_lock:
            if self._backfill_scheduled:
                return
            self._backfill_scheduled = True
        try:
            self._queue.put_nowait(("backfill", None))
        except queue.Full:
            with self._config_lock:
                self._backfill_scheduled = False

    def _run_worker(self):
        while not self._closed:
            try:
                kind, payload = self._queue.get(timeout=0.5)
            except queue.Empty:
                try:
                    self._maybe_refresh_open_reactions()
                except Exception:
                    pass
                continue
            try:
                if kind == "stop":
                    return
                if kind == "push":
                    self.process_push(payload)
                elif kind == "reaction_push":
                    self.process_reaction_push(payload)
                elif kind == "reaction_status":
                    self.process_reaction_status(payload)
                elif kind == "backfill":
                    with self._config_lock:
                        self._backfill_scheduled = False
                    self.run_backfill(min_interval=BACKFILL_MIN_INTERVAL_SECONDS)
            except Exception:
                pass
            finally:
                self._queue.task_done()

    def _resolve_chat_info(self, chat_id):
        now = self.clock()
        cached = self._chat_info_cache.get(chat_id)
        if cached and now - cached[0] < NAME_CACHE_TTL_SECONDS:
            self._chat_info_cache.move_to_end(chat_id)
            return cached[1]
        info = {}
        try:
            fetched = self.client.get_chat_info(chat_id)
            if isinstance(fetched, dict):
                info = fetched
        except Exception:
            info = {}
        self._chat_info_cache[chat_id] = (now, info)
        self._chat_info_cache.move_to_end(chat_id)
        while len(self._chat_info_cache) > NAME_CACHE_MAX:
            self._chat_info_cache.popitem(last=False)
        return info

    def _resolve_chat_name(self, chat_id, chat_info, chat_type, other_sender_name=""):
        name = _clean_label((chat_info or {}).get("name") or "")
        if not name and callable(self.chat_name_lookup):
            try:
                name = _clean_label(self.chat_name_lookup(chat_id, chat_info))
            except Exception:
                name = ""
        if not name and chat_type == "dm" and other_sender_name:
            name = other_sender_name
        return name

    def _resolve_sender_name(self, sender_id, raw=None, decoded=None, hint=""):
        sid = _norm_id(sender_id)
        for candidate in (
            hint,
            (decoded or {}).get("sender_name"),
            (decoded or {}).get("from_name"),
            (raw or {}).get("senderName"),
            (raw or {}).get("fromName"),
        ):
            clean = _clean_label(candidate or "", 64)
            if clean and sid:
                self._cache_sender_name(sid, clean)
                return clean
        if not sid:
            return ""
        now = self.clock()
        cached = self._name_cache.get(sid)
        if cached and now - cached[0] < NAME_CACHE_TTL_SECONDS:
            self._name_cache.move_to_end(sid)
            return cached[1]
        resolved = ""
        try:
            getter = getattr(self.client, "get_user_info", None)
            if callable(getter):
                user = getter(sid)
                if isinstance(user, dict):
                    resolved = _clean_label(
                        user.get("alias") or user.get("localizedName") or user.get("name") or user.get("enName") or "",
                        64,
                    )
            if not resolved and hasattr(self.client, "api"):
                resp = self.client.api("chatters.PullChattersByIdsRequest", {"chatterIds": [sid]})
                if isinstance(resp, dict):
                    entity = resp.get("entity") or resp
                    chatters = entity.get("chatters") if isinstance(entity, dict) else None
                    chatter = chatters.get(sid) if isinstance(chatters, dict) else None
                    if isinstance(chatter, dict):
                        resolved = _clean_label(
                            chatter.get("alias") or chatter.get("localizedName") or chatter.get("name") or chatter.get("enUsName") or chatter.get("enName") or "",
                            64,
                        )
        except Exception:
            resolved = ""
        self._cache_sender_name(sid, resolved)
        return resolved

    def _resolve_user_names(self, user_ids):
        """Batch-resolve user IDs to display names using cache, PullChattersByIdsRequest, and get_user_info."""
        now = self.clock()
        resolved = {}
        missing = []
        for raw_uid in user_ids:
            uid = _norm_id(raw_uid)
            if not uid or uid in resolved:
                continue
            cached = self._name_cache.get(uid)
            if cached and now - cached[0] < NAME_CACHE_TTL_SECONDS:
                self._name_cache.move_to_end(uid)
                resolved[uid] = cached[1]
            else:
                missing.append(uid)
        if not missing:
            return resolved
        lookup = missing[:MAX_REACTION_NAME_LOOKUPS]
        if hasattr(self.client, "api"):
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
                for uid, chatter in chatters.items():
                    norm = _norm_id(uid)
                    if not norm or not isinstance(chatter, dict):
                        continue
                    label = _clean_label(
                        chatter.get("alias") or chatter.get("localizedName") or chatter.get("name") or chatter.get("enUsName") or chatter.get("enName") or "",
                        64,
                    )
                    if label:
                        self._cache_sender_name(norm, label)
                        resolved[norm] = label
        getter = getattr(self.client, "get_user_info", None)
        for uid in lookup:
            if uid in resolved:
                continue
            label = ""
            if callable(getter):
                try:
                    user = getter(uid)
                    if isinstance(user, dict):
                        label = _clean_label(
                            user.get("alias") or user.get("localizedName") or user.get("name") or user.get("enUsName") or user.get("enName") or "",
                            64,
                        )
                except Exception:
                    label = ""
            self._cache_sender_name(uid, label)
            resolved[uid] = label
        return resolved

    def _cache_sender_name(self, sid, name):
        self._name_cache[sid] = (self.clock(), name)
        self._name_cache.move_to_end(sid)
        while len(self._name_cache) > NAME_CACHE_MAX:
            self._name_cache.popitem(last=False)

    def _pull_messages_by_ids(self, ids):
        ids = [i for i in ids if _norm_id(i)]
        if not ids:
            return {}
        try:
            result = self.client.api("messages.PullMessagesByIdsRequest", {"messageIds": ids})
            return {str(item.get("id")): item for item in (result or {}).get("messages", {}).values() if isinstance(item, dict)}
        except Exception:
            return {}

    def _pull_context_before(self, raw, chat_id, thread_id, limit):
        if limit <= 0:
            return []
        collected = {}
        parent_id = _norm_id(raw.get("parentId") or raw.get("rootId"))
        refs = [k for k in (parent_id, thread_id) if k and k != _norm_id(raw.get("id"))]
        if refs:
            for mid, item in self._pull_messages_by_ids(list(dict.fromkeys(refs))).items():
                if _visible_message(item, chat_id):
                    collected[mid] = item
        pos = _message_position(raw, thread_id)
        positions = list(range(max(0, pos - limit), pos)) if pos > 0 else []
        if positions:
            try:
                if thread_id:
                    resp = self.client.api(
                        "thread.PullThreadMessagesByPositionsRequest",
                        {
                            "threadId": thread_id,
                            "channelId": chat_id,
                            "positions": positions,
                            "onlyVisibleMessages": True,
                            "direction": 1,
                        },
                    )
                else:
                    resp = self.client.api(
                        "messages.PullMessagesByPositionsRequest",
                        {"chatId": chat_id, "positions": positions},
                    )
            except Exception:
                resp = {}
            for item in (resp or {}).get("messages", {}).values():
                if not isinstance(item, dict) or not _visible_message(item, chat_id):
                    continue
                item_id = _norm_id(item.get("id"))
                if not item_id:
                    continue
                item_thread = _norm_id(item.get("threadId"))
                if thread_id and item_thread != thread_id and item_id != thread_id:
                    continue
                if not thread_id and item.get("threadMessageType") in (2, "THREAD_REPLY_MESSAGE"):
                    continue
                collected[item_id] = item
        return sorted(collected.values(), key=lambda x: (int(x.get("createTime") or 0), str(x.get("id") or "")))

    def process_push(self, item):
        cfg = self.config
        if not cfg.enabled:
            return False
        raw = item.get("raw")
        if not isinstance(raw, dict):
            mid = item.get("msg_id")
            if not mid:
                return False
            raw = self._pull_messages_by_ids([mid]).get(mid)
            if not isinstance(raw, dict):
                return False
        return self.ingest_message(
            raw,
            pushed_at_me=bool(item.get("at_me")),
            pushed_at_all=bool(item.get("at_all")),
            sender_name_hint=item.get("sender_name") or "",
            fetch_context=True,
        )

    def _decode_message(self, raw, pushed_at_me=False):
        try:
            return self.decoders.message_dict(raw, at_me=pushed_at_me)
        except TypeError:
            return self.decoders.message_dict(raw)

    def _resolve_thread_id(self, raw, raw_kind, chat_info, msg_id):
        if raw_kind == 1:
            return ""
        mode = raw.get("threadMessageType", 0)
        if mode in (2, "THREAD_REPLY_MESSAGE"):
            return _norm_id(raw.get("threadId"))
        if mode in (1, "THREAD_ROOT_MESSAGE") or raw_kind == 3:
            return _norm_id(raw.get("threadId")) or msg_id
        if raw_kind == 2 and chat_info:
            checker = getattr(self.decoders, "is_thread_chat", None)
            if callable(checker) and checker(chat_info):
                return _norm_id(raw.get("threadId")) or msg_id
        return ""

    def ingest_message(self, raw, *, pushed_at_me=False, pushed_at_all=False,
                       sender_name_hint="", fetch_context=True):
        cfg = self.config
        if not cfg.enabled or not isinstance(raw, dict):
            return False
        chat_id = _norm_id(raw.get("chatId") or raw.get("channelId"))
        msg_id = _norm_id(raw.get("id"))
        if not chat_id or not msg_id or not _visible_message(raw, chat_id):
            return False
        if chat_id in cfg.excluded_chats:
            return False

        now = int(self.clock())
        created_at = int(raw.get("createTime") or 0) or now
        cutoff = now - cfg.retention_days * 86400
        if created_at < cutoff:
            return False

        decoded = self._decode_message(raw, pushed_at_me=pushed_at_me)
        raw_kind = int(decoded.get("chat_type") or raw.get("chatType") or 0)
        if raw_kind not in (1, 2, 3):
            return False

        sender_id = _norm_id(raw.get("fromId") or decoded.get("from_id"))
        from_bot = raw.get("fromType") in (2, "2", "BOT") or decoded.get("from_type") == 2
        is_mine = (sender_id == self.owner) and not from_bot and not _norm_id(raw.get("originalSenderId"))
        is_at_me, is_at_all = detect_mentions(raw, decoded, self.owner, pushed_at_me=pushed_at_me)
        if pushed_at_all:
            is_at_all = True

        # Fast-path skip checks before resolving chat info or calling APIs.
        # Note: in normal groups and DMs, quote-replies carry threadId=<quoted_msg_id> with
        # threadMessageType=0 even though no server thread exists. Only use that candidate to
        # probe watched_threads for topic-group replies; never fall back to it as thread_id.
        mode = raw.get("threadMessageType", 0)
        raw_thread_id = _norm_id(raw.get("threadId"))
        explicit_thread = ""
        if raw_kind != 1:
            if mode in (2, "THREAD_REPLY_MESSAGE"):
                explicit_thread = raw_thread_id
            elif mode in (1, "THREAD_ROOT_MESSAGE") or raw_kind == 3:
                explicit_thread = raw_thread_id or msg_id
        probe_thread = explicit_thread or (
            raw_thread_id if (raw_kind == 2 and raw_thread_id and raw_thread_id != msg_id) else ""
        )

        with self._db_lock:
            conn = self._ensure_db_locked()
            if self._is_sent_by_lever_locked(conn, msg_id):
                return False
            if conn.execute("SELECT 1 FROM messages WHERE msg_id=? AND is_context_only=0", (msg_id,)).fetchone():
                return False
            is_watched_thread = False
            if probe_thread:
                row = conn.execute(
                    "SELECT 1 FROM watched_threads WHERE chat_id=? AND thread_id=? AND expires_at>?",
                    (chat_id, probe_thread, now),
                ).fetchone()
                is_watched_thread = row is not None
            after_key = f"chat_after:{chat_id}"
            after_row = conn.execute("SELECT value FROM meta WHERE key=?", (after_key,)).fetchone()
            after_remaining = int(after_row[0]) if after_row and str(after_row[0]).isdigit() else 0

        triggers = []
        if raw_kind == 1 and cfg.direct_messages:
            triggers.append("dm")
        if is_mine and cfg.my_replies:
            triggers.append("my_reply")
        if is_at_me and cfg.mentions and not is_mine:
            triggers.append("mention")
        if is_at_all and cfg.mentions and cfg.include_all and not is_mine:
            triggers.append("mention_all")
        if is_watched_thread:
            triggers.append("watched_thread")
        if chat_id in cfg.watched_chats:
            triggers.append("watched_chat")

        is_trailing_context = not triggers and not explicit_thread and after_remaining > 0
        if not triggers and not is_trailing_context:
            return False

        text, links = extract_message_content(decoded, raw, self.decoders)
        if not text and not links:
            return False

        chat_info = self._resolve_chat_info(chat_id) if raw_kind != 1 else {}
        thread_chat = bool(chat_info and callable(getattr(self.decoders, "is_thread_chat", None)) and self.decoders.is_thread_chat(chat_info))
        chat_type = _chat_type_label(raw_kind, thread_chat=thread_chat)
        thread_id = self._resolve_thread_id(raw, raw_kind, chat_info, msg_id)

        if not thread_id and "watched_thread" in triggers:
            triggers = [t for t in triggers if t != "watched_thread"]
        if thread_id:
            is_trailing_context = False

        # Re-check watched_thread if topic-group thread_id was resolved from chat_info.
        if thread_id and thread_id != probe_thread and "watched_thread" not in triggers:
            with self._db_lock:
                conn = self._ensure_db_locked()
                row = conn.execute(
                    "SELECT 1 FROM watched_threads WHERE chat_id=? AND thread_id=? AND expires_at>?",
                    (chat_id, thread_id, now),
                ).fetchone()
                if row is not None:
                    triggers.append("watched_thread")
                    is_trailing_context = False

        if not triggers and not is_trailing_context:
            return False

        sender_name = self._resolve_sender_name(sender_id, raw=raw, decoded=decoded, hint=sender_name_hint)
        chat_name = self._resolve_chat_name(chat_id, chat_info, chat_type, other_sender_name="" if is_mine else sender_name)
        app_link = _build_app_link(self.domain, chat_info, raw)
        thread_key = _thread_key_for(chat_id, chat_type, thread_id)
        parent_id = _norm_id(raw.get("parentId") or raw.get("rootId"))
        if parent_id == msg_id:
            parent_id = ""
        position = _message_position(raw, thread_id)

        context_rows = []
        if fetch_context and triggers and cfg.context_before > 0:
            for ctx_raw in self._pull_context_before(raw, chat_id, thread_id, cfg.context_before):
                ctx_id = _norm_id(ctx_raw.get("id"))
                if not ctx_id or ctx_id == msg_id:
                    continue
                ctx_created = int(ctx_raw.get("createTime") or 0) or created_at
                if ctx_created < cutoff:
                    continue
                ctx_dec = self._decode_message(ctx_raw)
                ctx_text, ctx_links = extract_message_content(ctx_dec, ctx_raw, self.decoders)
                if not ctx_text and not ctx_links:
                    continue
                ctx_sender = _norm_id(ctx_raw.get("fromId") or ctx_dec.get("from_id"))
                ctx_bot = ctx_raw.get("fromType") in (2, "2", "BOT") or ctx_dec.get("from_type") == 2
                ctx_mine = (ctx_sender == self.owner) and not ctx_bot and not _norm_id(ctx_raw.get("originalSenderId"))
                ctx_at_me, ctx_at_all = detect_mentions(ctx_raw, ctx_dec, self.owner)
                ctx_sender_name = self._resolve_sender_name(ctx_sender, raw=ctx_raw, decoded=ctx_dec)
                ctx_parent = _norm_id(ctx_raw.get("parentId") or ctx_raw.get("rootId"))
                if ctx_parent == ctx_id:
                    ctx_parent = ""
                ctx_pos = _message_position(ctx_raw, thread_id)
                context_rows.append((
                    ctx_id, chat_id, chat_name, chat_type, thread_key, thread_id, ctx_parent, ctx_pos,
                    ctx_sender, ctx_sender_name, int(ctx_bot), int(ctx_mine), int(ctx_at_me), int(ctx_at_all),
                    int(ctx_dec.get("msg_type") or ctx_raw.get("type") or 0),
                    ctx_text, json.dumps(ctx_links, ensure_ascii=False), app_link,
                    "context", 1, ctx_created, now,
                ))

        with self._db_lock:
            conn = self._ensure_db_locked()
            if self._is_sent_by_lever_locked(conn, msg_id):
                return False
            for row in context_rows:
                conn.execute(
                    """INSERT OR IGNORE INTO messages(
                        msg_id, chat_id, chat_name, chat_type, thread_key, thread_id, parent_id, position,
                        sender_id, sender_name, from_bot, is_mine, is_at_me, is_at_all, msg_type,
                        text, links_json, app_link, trigger_reason, is_context_only, created_at, captured_at
                    ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                    row,
                )

            existing = conn.execute(
                "SELECT trigger_reason, is_context_only FROM messages WHERE msg_id=?", (msg_id,)
            ).fetchone()
            is_context_only = 1 if is_trailing_context else 0
            reason_csv = "context" if is_trailing_context else _merge_csv("", triggers)
            if existing is None:
                conn.execute(
                    """INSERT INTO messages(
                        msg_id, chat_id, chat_name, chat_type, thread_key, thread_id, parent_id, position,
                        sender_id, sender_name, from_bot, is_mine, is_at_me, is_at_all, msg_type,
                        text, links_json, app_link, trigger_reason, is_context_only, created_at, captured_at
                    ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                    (
                        msg_id, chat_id, chat_name, chat_type, thread_key, thread_id, parent_id, position,
                        sender_id, sender_name, int(from_bot), int(is_mine), int(is_at_me), int(is_at_all),
                        int(decoded.get("msg_type") or raw.get("type") or 0),
                        text, json.dumps(links, ensure_ascii=False), app_link,
                        reason_csv, is_context_only, created_at, now,
                    ),
                )
            elif triggers:
                merged = _merge_csv(
                    "" if existing[0] == "context" else existing[0],
                    triggers,
                )
                conn.execute(
                    """UPDATE messages
                       SET trigger_reason=?, is_context_only=0,
                           chat_name=CASE WHEN ?<>'' THEN ? ELSE chat_name END,
                           sender_name=CASE WHEN ?<>'' THEN ? ELSE sender_name END,
                           app_link=CASE WHEN ?<>'' THEN ? ELSE app_link END
                       WHERE msg_id=?""",
                    (merged, chat_name, chat_name, sender_name, sender_name, app_link, app_link, msg_id),
                )

            if thread_id and (is_mine or is_at_me or (is_at_all and cfg.include_all)):
                watch_reason = "my_reply" if is_mine else "mention"
                conn.execute(
                    """INSERT INTO watched_threads(chat_id, thread_id, reason, updated_at, expires_at)
                       VALUES(?,?,?,?,?)
                       ON CONFLICT(chat_id, thread_id) DO UPDATE
                       SET reason=excluded.reason, updated_at=excluded.updated_at, expires_at=excluded.expires_at""",
                    (chat_id, thread_id, watch_reason, now, now + WATCHED_THREAD_TTL_SECONDS),
                )

            if not thread_id and raw_kind != 1:
                if triggers and cfg.context_after > 0:
                    conn.execute(
                        "INSERT OR REPLACE INTO meta(key, value) VALUES(?, ?)",
                        (after_key, str(cfg.context_after)),
                    )
                elif is_trailing_context:
                    remaining = max(0, after_remaining - 1)
                    if remaining > 0:
                        conn.execute(
                            "INSERT OR REPLACE INTO meta(key, value) VALUES(?, ?)",
                            (after_key, str(remaining)),
                        )
                    else:
                        conn.execute("DELETE FROM meta WHERE key=?", (after_key,))

            bump_seq = bool(triggers) and (existing is None or existing[1] == 1)
            self._refresh_thread_locked(conn, thread_key, chat_id, chat_name, chat_type, thread_id, app_link, bump_seq)
            self._prune_locked(force=False)
            conn.commit()
        if context_rows:
            self.sync_reactions_for_messages([row[0] for row in context_rows])
        return True

    def _pull_reactions_raw(self, msg_ids):
        ids = list(dict.fromkeys(mid for mid in (_norm_id(x) for x in msg_ids) if mid))
        if not ids or not hasattr(self.client, "api"):
            return None
        merged_by_msg = {}
        got_valid = False
        for offset in range(0, len(ids), REACTION_PULL_BATCH_SIZE):
            batch = ids[offset:offset + REACTION_PULL_BATCH_SIZE]
            try:
                resp = self.client.api(
                    "reactions.PullReactionsRequest",
                    {"messageIds": batch, "fetchUsers": True, "fetchChatters": True},
                )
            except Exception:
                continue
            if not _is_reaction_pull_response(resp):
                continue
            got_valid = True
            for mid in batch:
                merged_by_msg.setdefault(mid, [])
            for mr in resp.get("messageReactions") or ():
                if not isinstance(mr, dict):
                    continue
                mid = _norm_id(mr.get("messageId"))
                if not mid or mid not in merged_by_msg:
                    continue
                merged_by_msg[mid] = _extract_reactions_from_message_reaction(mr, self.owner)
            for status in resp.get("selfReactionStatus") or ():
                if not isinstance(status, dict):
                    continue
                mid = _norm_id(status.get("messageId"))
                rtype = _clean_reaction_type(status.get("reactionType") or "")
                if not mid or not rtype or mid not in merged_by_msg:
                    continue
                uid = _norm_id(status.get("userId")) or self.owner
                is_cancelled = bool(status.get("isCancelled"))
                existing = merged_by_msg[mid]
                if is_cancelled:
                    merged_by_msg[mid] = [r for r in existing if not (r[0] == rtype and r[1] == uid)]
                elif not any(r[0] == rtype and r[1] == uid for r in existing):
                    ts = _normalize_ts(status.get("nanoUpdateTime"))
                    existing.append((rtype, uid, int(uid == self.owner), ts))
        return merged_by_msg if got_valid else None

    def _replace_message_reactions(self, reactions_by_msg):
        """Persist full reaction snapshots for existing archived messages and refresh their threads."""
        if not reactions_by_msg:
            return 0
        all_user_ids = []
        for rows in reactions_by_msg.values():
            for _, uid, _, _ in rows:
                if uid and uid not in all_user_ids:
                    all_user_ids.append(uid)
        names = self._resolve_user_names(all_user_ids) if all_user_ids else {}

        updated_msgs = 0
        with self._db_lock:
            conn = self._ensure_db_locked()
            affected_threads = {}
            for mid, rows in reactions_by_msg.items():
                msg_row = conn.execute(
                    "SELECT thread_key, chat_id, chat_name, chat_type, thread_id, app_link FROM messages WHERE msg_id=?",
                    (mid,),
                ).fetchone()
                if msg_row is None:
                    continue
                existing_rows = conn.execute(
                    "SELECT reaction_type, user_id, user_name, is_mine, updated_at FROM message_reactions WHERE msg_id=? ORDER BY reaction_type, user_id",
                    (mid,),
                ).fetchall()
                existing_names = {r[1]: r[2] for r in existing_rows if r[2]}
                next_rows = []
                for rtype, uid, is_mine, ts in rows:
                    uname = names.get(uid) or existing_names.get(uid) or ""
                    next_rows.append((rtype, uid, uname, int(is_mine), int(ts or 0)))
                next_rows.sort(key=lambda item: (item[0], item[1]))
                if [(r[0], r[1], r[3], r[4]) for r in existing_rows] == [(r[0], r[1], r[3], r[4]) for r in next_rows]:
                    # Refresh user_name if we newly resolved one, without rewriting threads unnecessarily.
                    if existing_rows == next_rows:
                        continue
                conn.execute("DELETE FROM message_reactions WHERE msg_id=?", (mid,))
                if next_rows:
                    conn.executemany(
                        """INSERT OR REPLACE INTO message_reactions(
                            msg_id, reaction_type, user_id, user_name, is_mine, updated_at
                        ) VALUES(?,?,?,?,?,?)""",
                        [(mid, rtype, uid, uname, is_mine, ts) for rtype, uid, uname, is_mine, ts in next_rows],
                    )
                updated_msgs += 1
                affected_threads[msg_row[0]] = msg_row[1:]
            for tkey, meta_tuple in affected_threads.items():
                self._refresh_thread_locked(conn, tkey, *meta_tuple, bump_seq=False)
            if updated_msgs:
                conn.commit()
        return updated_msgs

    def sync_reactions_for_messages(self, msg_ids):
        """Pull authoritative reactions for archived message IDs via reactions.PullReactionsRequest."""
        if self._closed or not self.config.enabled:
            return 0
        ids = list(dict.fromkeys(mid for mid in (_norm_id(x) for x in msg_ids) if mid))
        if not ids:
            return 0
        with self._db_lock:
            conn = self._ensure_db_locked()
            placeholders = ",".join("?" for _ in ids)
            present = [
                row[0]
                for row in conn.execute(f"SELECT msg_id FROM messages WHERE msg_id IN ({placeholders})", ids).fetchall()
            ]
        if not present:
            return 0
        pulled = self._pull_reactions_raw(present)
        if pulled is None:
            return 0
        return self._replace_message_reactions(pulled)

    def process_reaction_push(self, payload):
        """Handle reactions.PushReactions (cmd 27) for already-archived messages."""
        if self._closed or not self.config.enabled or not isinstance(payload, dict):
            return 0
        msg_reactions = payload.get("messageReactions") or []
        extra_infos = payload.get("reactionExtraInfos") if isinstance(payload.get("reactionExtraInfos"), dict) else {}
        candidate_ids = []
        mr_by_id = {}
        for mr in msg_reactions:
            if not isinstance(mr, dict):
                continue
            mid = _norm_id(mr.get("messageId"))
            if mid:
                mr_by_id[mid] = mr
                if mid not in candidate_ids:
                    candidate_ids.append(mid)
        for raw_mid in extra_infos.keys():
            mid = _norm_id(raw_mid)
            if mid and mid not in candidate_ids:
                candidate_ids.append(mid)
        if not candidate_ids:
            return 0
        with self._db_lock:
            conn = self._ensure_db_locked()
            placeholders = ",".join("?" for _ in candidate_ids)
            present = [
                row[0]
                for row in conn.execute(
                    f"SELECT msg_id FROM messages WHERE msg_id IN ({placeholders})",
                    candidate_ids,
                ).fetchall()
            ]
        if not present:
            return 0

        # Prefer authoritative PullReactionsRequest so partial pushes and large-group self status stay exact.
        pulled = self._pull_reactions_raw(present)
        if pulled is not None:
            return self._replace_message_reactions(pulled)

        # Fallback: apply PushReactions payload directly.
        now = int(self.clock())
        direct_replace = {}
        delta_ops = []
        for mid in present:
            mr = mr_by_id.get(mid)
            if mr is not None:
                direct_replace[mid] = _extract_reactions_from_message_reaction(mr, self.owner)
            elif mid in extra_infos and isinstance(extra_infos[mid], dict):
                info = extra_infos[mid]
                rtype = _clean_reaction_type(info.get("type") or "")
                uid = _norm_id(info.get("reactionChatterId"))
                if rtype and uid:
                    delta_ops.append((mid, rtype, uid, bool(info.get("isCancelled")), now))

        updated = 0
        if direct_replace:
            updated += self._replace_message_reactions(direct_replace)
        if delta_ops:
            updated += self._apply_reaction_deltas(delta_ops)
        return updated

    def process_reaction_status(self, payload):
        """Handle reactions.PushReactionStatus (cmd 137) delta updates for already-archived messages."""
        if self._closed or not self.config.enabled or not isinstance(payload, dict):
            return 0
        entries = []
        for item in payload.get("userReactionStatus") or ():
            if isinstance(item, dict):
                entries.append(item)
        with_users = payload.get("reactionStatusWithUsers")
        if isinstance(with_users, dict) and isinstance(with_users.get("reactionStatus"), dict):
            entries.append(with_users["reactionStatus"])
        if not entries:
            return 0
        now = int(self.clock())
        deltas = []
        for item in entries:
            mid = _norm_id(item.get("messageId"))
            rtype = _clean_reaction_type(item.get("reactionType") or "")
            uid = _norm_id(item.get("userId")) or self.owner
            if not mid or not rtype or not uid:
                continue
            ts = _normalize_ts(item.get("nanoUpdateTime")) or now
            deltas.append((mid, rtype, uid, bool(item.get("isCancelled")), ts))
        if not deltas:
            return 0
        return self._apply_reaction_deltas(deltas)

    def _apply_reaction_deltas(self, deltas):
        candidate_ids = list(dict.fromkeys(d[0] for d in deltas))
        with self._db_lock:
            conn = self._ensure_db_locked()
            placeholders = ",".join("?" for _ in candidate_ids)
            msg_meta = {
                row[0]: row[1:]
                for row in conn.execute(
                    f"SELECT msg_id, thread_key, chat_id, chat_name, chat_type, thread_id, app_link FROM messages WHERE msg_id IN ({placeholders})",
                    candidate_ids,
                ).fetchall()
            }
        if not msg_meta:
            return 0
        active_uids = [d[2] for d in deltas if d[0] in msg_meta and not d[3]]
        names = self._resolve_user_names(active_uids) if active_uids else {}
        updated = 0
        with self._db_lock:
            conn = self._ensure_db_locked()
            affected_threads = {}
            for mid, rtype, uid, is_cancelled, ts in deltas:
                meta = msg_meta.get(mid)
                if meta is None:
                    continue
                if is_cancelled:
                    cur = conn.execute(
                        "DELETE FROM message_reactions WHERE msg_id=? AND reaction_type=? AND user_id=?",
                        (mid, rtype, uid),
                    )
                    if cur.rowcount:
                        updated += 1
                        affected_threads[meta[0]] = meta[1:]
                else:
                    uname = names.get(uid) or ""
                    conn.execute(
                        """INSERT OR REPLACE INTO message_reactions(
                            msg_id, reaction_type, user_id, user_name, is_mine, updated_at
                        ) VALUES(?,?,?,?,?,?)""",
                        (mid, rtype, uid, uname, int(uid == self.owner), int(ts or 0)),
                    )
                    updated += 1
                    affected_threads[meta[0]] = meta[1:]
            for tkey, meta_tuple in affected_threads.items():
                self._refresh_thread_locked(conn, tkey, *meta_tuple, bump_seq=False)
            if updated:
                conn.commit()
        return updated

    def _maybe_refresh_open_reactions(self):
        cfg = self.config
        if self._closed or not cfg.enabled:
            return 0
        now = int(self.clock())
        if self._last_reaction_refresh and now - self._last_reaction_refresh < REACTION_REFRESH_INTERVAL_SECONDS:
            return 0
        self._last_reaction_refresh = now
        since = now - min(REACTION_REFRESH_WINDOW_SECONDS, cfg.retention_days * 86400)
        with self._db_lock:
            if self._conn is None and not self.db_path.exists():
                return 0
            conn = self._ensure_db_locked()
            rows = conn.execute(
                """SELECT DISTINCT m.msg_id
                   FROM threads t
                   JOIN messages m ON m.thread_key = t.thread_key
                   WHERE t.last_msg_at >= ?
                     AND (
                         (t.last_sender_is_me = 0 AND t.other_last_msg_at > t.my_last_reply_at AND t.my_acked_latest_other = 0)
                         OR (t.last_sender_is_me = 1 AND t.my_last_reply_at > 0 AND t.other_acked_latest_mine = 0)
                     )
                     AND (m.msg_id = t.last_msg_id OR m.msg_id = t.last_signal_id)
                   ORDER BY m.created_at DESC
                   LIMIT ?""",
                (since, REACTION_REFRESH_MAX_MESSAGES),
            ).fetchall()
        if not rows:
            return 0
        return self.sync_reactions_for_messages([row[0] for row in rows])

    def _next_seq_locked(self, conn):
        row = conn.execute("SELECT value FROM meta WHERE key='seq'").fetchone()
        current = int(row[0]) if row and str(row[0]).isdigit() else 0
        nxt = current + 1
        conn.execute("INSERT OR REPLACE INTO meta(key, value) VALUES('seq', ?)", (str(nxt),))
        return nxt

    def _refresh_thread_locked(self, conn, thread_key, chat_id, chat_name, chat_type, thread_id, app_link, bump_seq):
        rows = conn.execute(
            """SELECT msg_id, chat_name, sender_id, sender_name, is_mine, text, trigger_reason,
                      is_context_only, created_at, app_link
               FROM messages WHERE thread_key=?
               ORDER BY created_at ASC, msg_id ASC""",
            (thread_key,),
        ).fetchall()
        if not rows:
            conn.execute("DELETE FROM threads WHERE thread_key=?", (thread_key,))
            return

        resolved_chat_name = chat_name
        resolved_link = app_link
        triggers = []
        trigger_seen = set()
        participants = []
        part_seen = set()
        signal_count = 0
        last_signal_at = 0
        last_signal_id = ""
        my_last_reply_at = 0
        my_last_signal_at = 0
        other_last_msg_at = 0
        other_last_signal_at = 0
        first_signal_text = ""

        for mid, cname, sid, sname, is_mine, text, reason, ctx_only, created_at, link in rows:
            if cname and not resolved_chat_name:
                resolved_chat_name = cname
            if link and not resolved_link:
                resolved_link = link
            label = sname or ("我" if is_mine else sid)
            if label and label not in part_seen and len(participants) < 20:
                part_seen.add(label)
                participants.append(label)
            if not ctx_only:
                signal_count += 1
                last_signal_at = created_at
                last_signal_id = mid
                if not first_signal_text and text:
                    first_signal_text = text
                for part in str(reason or "").split(","):
                    p = part.strip()
                    if p and p != "context" and p not in trigger_seen:
                        trigger_seen.add(p)
                        triggers.append(p)
            if is_mine:
                if created_at > my_last_reply_at:
                    my_last_reply_at = created_at
                if not ctx_only and created_at > my_last_signal_at:
                    my_last_signal_at = created_at
            else:
                if created_at > other_last_msg_at:
                    other_last_msg_at = created_at
                if not ctx_only and created_at > other_last_signal_at:
                    other_last_signal_at = created_at

        if my_last_signal_at == 0:
            my_last_signal_at = my_last_reply_at
        if other_last_signal_at == 0:
            other_last_signal_at = other_last_msg_at

        msg_meta_by_id = {r[0]: (bool(r[4]), int(r[8] or 0)) for r in rows}
        reaction_rows = conn.execute(
            """SELECT r.msg_id, r.reaction_type, r.user_id, r.user_name, r.is_mine, r.updated_at
               FROM message_reactions r
               JOIN messages m ON m.msg_id = r.msg_id
               WHERE m.thread_key = ?
               ORDER BY r.updated_at ASC, r.reaction_type ASC, r.user_id ASC""",
            (thread_key,),
        ).fetchall()

        reactions_by_msg = {}
        my_last_reaction_at = 0
        other_last_reaction_at = 0
        my_acked_latest_other = 0
        other_acked_latest_mine = 0
        last_reaction_at = 0

        for r_mid, r_type, r_uid, r_uname, r_is_mine, r_updated_at in reaction_rows:
            reactions_by_msg.setdefault(r_mid, []).append((r_type, r_uid, r_uname, bool(r_is_mine), int(r_updated_at or 0)))
            m_info = msg_meta_by_id.get(r_mid)
            if m_info is None:
                continue
            m_is_mine, m_created_at = m_info
            eff_ts = max(int(r_updated_at or 0), m_created_at)
            if eff_ts > last_reaction_at:
                last_reaction_at = eff_ts
            # Only my reactions on others' messages count as my acknowledgement;
            # only others' reactions on my messages count as others' acknowledgement.
            if r_is_mine and not m_is_mine:
                if eff_ts > my_last_reaction_at:
                    my_last_reaction_at = eff_ts
                if other_last_signal_at > 0 and m_created_at >= other_last_signal_at:
                    my_acked_latest_other = 1
            elif not r_is_mine and m_is_mine:
                if eff_ts > other_last_reaction_at:
                    other_last_reaction_at = eff_ts
                if my_last_signal_at > 0 and m_created_at >= my_last_signal_at:
                    other_acked_latest_mine = 1

        first = rows[0]
        last = rows[-1]
        summary_msg_id = last[0] if reactions_by_msg.get(last[0]) else (
            last_signal_id if last_signal_id and reactions_by_msg.get(last_signal_id) else ""
        )
        last_reactions_summary = []
        if summary_msg_id:
            grouped = OrderedDict()
            for r_type, r_uid, r_uname, r_is_mine, _ in reactions_by_msg.get(summary_msg_id, ()):
                entry = grouped.get(r_type)
                if entry is None:
                    entry = {"type": r_type, "count": 0, "users": [], "hasMine": False}
                    grouped[r_type] = entry
                entry["count"] += 1
                if r_is_mine:
                    entry["hasMine"] = True
                label = "我" if r_is_mine else (r_uname or r_uid)
                if label and label not in entry["users"] and len(entry["users"]) < MAX_REACTION_USERS_PER_SUMMARY:
                    entry["users"].append(label)
            last_reactions_summary = list(grouped.values())

        if chat_type == "dm" and not resolved_chat_name:
            for _, _, sid, sname, is_mine, *_ in rows:
                if not is_mine and (sname or sid):
                    resolved_chat_name = sname or sid
                    break

        base_name = resolved_chat_name or chat_id
        snippet_source = first[5] if thread_id else (first_signal_text or last[5])
        snippet = _preview(snippet_source, 48)
        if chat_type == "dm":
            title = base_name
        elif snippet:
            title = f"{base_name} · {snippet}"
        else:
            title = base_name

        existing_seq_row = conn.execute("SELECT updated_seq FROM threads WHERE thread_key=?", (thread_key,)).fetchone()
        updated_seq = existing_seq_row[0] if existing_seq_row else 0
        if bump_seq:
            updated_seq = self._next_seq_locked(conn)

        conn.execute(
            """INSERT INTO threads(
                thread_key, chat_id, chat_name, chat_type, thread_id, title, triggers, participants_json,
                message_count, signal_count, first_msg_at, last_msg_at, last_msg_id,
                last_signal_at, last_signal_id, last_sender_id, last_sender_name, last_sender_is_me,
                last_preview, my_last_reply_at, other_last_msg_at,
                my_last_reaction_at, other_last_reaction_at, my_acked_latest_other, other_acked_latest_mine,
                last_reaction_at, last_reactions_json, app_link, updated_seq
            ) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
            ON CONFLICT(thread_key) DO UPDATE SET
                chat_name=excluded.chat_name,
                chat_type=excluded.chat_type,
                title=excluded.title,
                triggers=excluded.triggers,
                participants_json=excluded.participants_json,
                message_count=excluded.message_count,
                signal_count=excluded.signal_count,
                first_msg_at=excluded.first_msg_at,
                last_msg_at=excluded.last_msg_at,
                last_msg_id=excluded.last_msg_id,
                last_signal_at=excluded.last_signal_at,
                last_signal_id=excluded.last_signal_id,
                last_sender_id=excluded.last_sender_id,
                last_sender_name=excluded.last_sender_name,
                last_sender_is_me=excluded.last_sender_is_me,
                last_preview=excluded.last_preview,
                my_last_reply_at=excluded.my_last_reply_at,
                other_last_msg_at=excluded.other_last_msg_at,
                my_last_reaction_at=excluded.my_last_reaction_at,
                other_last_reaction_at=excluded.other_last_reaction_at,
                my_acked_latest_other=excluded.my_acked_latest_other,
                other_acked_latest_mine=excluded.other_acked_latest_mine,
                last_reaction_at=excluded.last_reaction_at,
                last_reactions_json=excluded.last_reactions_json,
                app_link=excluded.app_link,
                updated_seq=excluded.updated_seq""",
            (
                thread_key, chat_id, resolved_chat_name, chat_type, thread_id, title,
                ",".join(triggers), json.dumps(participants, ensure_ascii=False),
                len(rows), signal_count, first[8], last[8], last[0],
                last_signal_at, last_signal_id, last[2], last[3], int(last[4]),
                _preview(last[5], 140), my_last_reply_at, other_last_msg_at,
                my_last_reaction_at, other_last_reaction_at, my_acked_latest_other, other_acked_latest_mine,
                last_reaction_at, json.dumps(last_reactions_summary, ensure_ascii=False),
                resolved_link, updated_seq,
            ),
        )

    def _prune_locked(self, force=False):
        now = int(self.clock())
        if not force and now - self._last_prune < PRUNE_INTERVAL_SECONDS:
            return
        self._last_prune = now
        conn = self._conn
        if conn is None:
            return
        cfg = self.config
        cutoff = now - cfg.retention_days * 86400
        affected = [
            row[0]
            for row in conn.execute("SELECT DISTINCT thread_key FROM messages WHERE created_at < ?", (cutoff,)).fetchall()
        ]
        if affected:
            conn.execute("DELETE FROM messages WHERE created_at < ?", (cutoff,))
            conn.execute("DELETE FROM message_reactions WHERE msg_id NOT IN (SELECT msg_id FROM messages)")
            for tkey in affected:
                meta_row = conn.execute(
                    "SELECT chat_id, chat_name, chat_type, thread_id, app_link FROM threads WHERE thread_key=?",
                    (tkey,),
                ).fetchone()
                if meta_row:
                    self._refresh_thread_locked(conn, tkey, *meta_row, bump_seq=False)
                else:
                    conn.execute("DELETE FROM threads WHERE thread_key=?", (tkey,))
        conn.execute("DELETE FROM watched_threads WHERE expires_at <= ?", (now,))
        conn.execute("DELETE FROM sent_messages WHERE created_at < ?", (now - SENT_ID_TTL_SECONDS,))

    def _unwatch_threads(self, pairs):
        if not pairs or self._closed:
            return
        with self._db_lock:
            conn = self._ensure_db_locked()
            conn.executemany(
                "DELETE FROM watched_threads WHERE chat_id=? AND thread_id=?",
                pairs,
            )
            conn.commit()

    def _fetch_thread_metadata(self, thread_ids):
        if not thread_ids:
            return {}, None
        try:
            resp = self.client.api("thread.PullThreadsByIDsRequest", {"threadIds": list(thread_ids)})
        except Exception as err:
            return None, err
        if not isinstance(resp, dict):
            return None, None
        if isinstance(resp.get("threads"), dict):
            return resp["threads"], None
        if resp == {}:
            return {}, None
        return None, None

    def run_backfill(self, *, min_interval=0):
        """Best-effort bounded catch-up after websocket reconnect or sleep."""
        cfg = self.config
        if not cfg.enabled or self._closed:
            return 0
        now = int(self.clock())
        since = now - min(BACKFILL_WINDOW_SECONDS, cfg.retention_days * 86400)
        with self._db_lock:
            conn = self._ensure_db_locked()
            if min_interval > 0:
                last_row = conn.execute("SELECT value FROM meta WHERE key='last_backfill_at'").fetchone()
                last_run = int(last_row[0]) if last_row and str(last_row[0]).isdigit() else 0
                if last_run > 0 and 0 <= now - last_run < min_interval:
                    return 0
            conn.execute("INSERT OR REPLACE INTO meta(key, value) VALUES('last_backfill_at', ?)", (str(now),))
            conn.commit()
            chat_rows = conn.execute(
                """SELECT chat_id, MAX(position) FROM messages
                   WHERE thread_id='' AND position>0 AND created_at>=?
                   GROUP BY chat_id ORDER BY MAX(created_at) DESC LIMIT ?""",
                (since, BACKFILL_MAX_CHATS),
            ).fetchall()
            thread_rows = conn.execute(
                """SELECT w.chat_id, w.thread_id, COALESCE(MAX(m.position), -1)
                   FROM watched_threads w
                   LEFT JOIN messages m ON m.chat_id=w.chat_id AND m.thread_id=w.thread_id
                   WHERE w.expires_at>?
                   GROUP BY w.chat_id, w.thread_id
                   ORDER BY w.updated_at DESC LIMIT ?""",
                (now, BACKFILL_MAX_THREADS),
            ).fetchall()

        known_chats = {cid: int(pos or 0) for cid, pos in chat_rows}
        # Include watched chats that may not have messages recorded yet (check chat info last pos).
        for cid in sorted(cfg.watched_chats):
            if cid not in known_chats and cid not in cfg.excluded_chats and len(known_chats) < BACKFILL_MAX_CHATS:
                info = self._resolve_chat_info(cid)
                last_pos = int((info or {}).get("lastMessagePosition") or 0)
                if last_pos > 0:
                    known_chats[cid] = max(0, last_pos - min(BACKFILL_MAX_POSITIONS, 15))

        # Opportunistically discover recently active DMs / @me chats when client exposes a list helper.
        for method_name in ("list_chats", "get_chats"):
            finder = getattr(self.client, method_name, None)
            if callable(finder):
                try:
                    listed = finder() or []
                except Exception:
                    listed = []
                if not isinstance(listed, (list, tuple)):
                    continue
                for entry in listed:
                    if not isinstance(entry, dict) or len(known_chats) >= BACKFILL_MAX_CHATS:
                        break
                    cid = _norm_id(entry.get("chatId") or entry.get("chat_id") or entry.get("id"))
                    if not cid or cid in cfg.excluded_chats or cid in known_chats:
                        continue
                    is_dm = entry.get("type") in (1, "dm", "p2p") or entry.get("chatType") == 1
                    has_at = bool(entry.get("isAtMe") or entry.get("atMe") or entry.get("hasAtMe"))
                    if (is_dm and cfg.direct_messages) or (has_at and cfg.mentions):
                        last_pos = int(entry.get("lastMessagePosition") or entry.get("last_position") or 0)
                        if last_pos > 0:
                            known_chats[cid] = max(0, last_pos - min(BACKFILL_MAX_POSITIONS, 15))
                break

        ingested = 0
        for cid, max_pos in known_chats.items():
            if self._closed or cid in cfg.excluded_chats or max_pos < 0:
                continue
            positions = list(range(max_pos + 1, max_pos + 1 + BACKFILL_MAX_POSITIONS))
            try:
                resp = self.client.api(
                    "messages.PullMessagesByPositionsRequest",
                    {"chatId": cid, "positions": positions},
                )
            except Exception:
                continue
            items = sorted(
                (m for m in (resp or {}).get("messages", {}).values() if isinstance(m, dict)),
                key=lambda x: (int(x.get("createTime") or 0), str(x.get("id") or "")),
            )
            for raw in items:
                if int(raw.get("createTime") or 0) < since:
                    continue
                if raw.get("threadMessageType") in (2, "THREAD_REPLY_MESSAGE"):
                    continue
                if self.ingest_message(raw, fetch_context=True):
                    ingested += 1

        eligible_threads = [
            (cid, tid, int(max_pos if max_pos is not None else -1))
            for cid, tid, max_pos in thread_rows
            if cid and tid and cid not in cfg.excluded_chats
        ]
        if eligible_threads and not self._closed:
            threads_meta, meta_err = self._fetch_thread_metadata([tid for _, tid, _ in eligible_threads])
            if meta_err is None or isinstance(meta_err, ValueError):
                missing_threads = []
                for cid, tid, max_pos in eligible_threads:
                    if self._closed:
                        break
                    start_pos = max(0, max_pos + 1)
                    end_pos = start_pos + BACKFILL_MAX_POSITIONS
                    if threads_meta is not None:
                        info = threads_meta.get(tid)
                        if not isinstance(info, dict) or info.get("isNoTraceRemoved"):
                            missing_threads.append((cid, tid))
                            continue
                        reply_count = info.get("replyCount")
                        if reply_count is not None:
                            try:
                                if int(reply_count) <= 0:
                                    continue
                            except (TypeError, ValueError):
                                pass
                        last_pos = info.get("lastMessagePosition")
                        if last_pos is not None:
                            try:
                                last_pos_int = int(last_pos)
                            except (TypeError, ValueError):
                                last_pos_int = None
                            if last_pos_int is not None:
                                if last_pos_int < start_pos:
                                    continue
                                end_pos = min(last_pos_int + 1, end_pos)
                    positions = list(range(start_pos, end_pos))
                    if not positions:
                        continue
                    try:
                        resp = self.client.api(
                            "thread.PullThreadMessagesByPositionsRequest",
                            {
                                "threadId": tid,
                                "channelId": cid,
                                "positions": positions,
                                "onlyVisibleMessages": True,
                                "direction": 2,
                            },
                        )
                    except Exception as err:
                        if _is_missing_thread_error(err):
                            missing_threads.append((cid, tid))
                        continue
                    items = sorted(
                        (m for m in (resp or {}).get("messages", {}).values() if isinstance(m, dict)),
                        key=lambda x: (int(x.get("createTime") or 0), str(x.get("id") or "")),
                    )
                    for raw in items:
                        if int(raw.get("createTime") or 0) < since:
                            continue
                        if self.ingest_message(raw, fetch_context=False):
                            ingested += 1
                if missing_threads:
                    self._unwatch_threads(missing_threads)

        if not self._closed:
            self._backfill_recent_reactions(now, cfg)
        return ingested

    def _backfill_recent_reactions(self, now, cfg):
        """Sync reactions for recent archived signal messages (catches missed pushes & pre-upgrade archives)."""
        reaction_since = now - min(BACKFILL_REACTION_WINDOW_SECONDS, cfg.retention_days * 86400)
        with self._db_lock:
            conn = self._ensure_db_locked()
            # Prioritize each active thread's latest message / signal message, then recent signal messages.
            priority_rows = conn.execute(
                """SELECT last_msg_id, last_signal_id FROM threads
                   WHERE last_msg_at >= ?
                   ORDER BY last_msg_at DESC
                   LIMIT ?""",
                (reaction_since, BACKFILL_MAX_REACTION_MESSAGES),
            ).fetchall()
            recent_rows = conn.execute(
                """SELECT msg_id FROM messages
                   WHERE created_at >= ? AND is_context_only = 0
                   ORDER BY created_at DESC
                   LIMIT ?""",
                (reaction_since, BACKFILL_MAX_REACTION_MESSAGES),
            ).fetchall()
        ordered_ids = []
        seen = set()
        for last_mid, sig_mid in priority_rows:
            for candidate in (last_mid, sig_mid):
                mid = _norm_id(candidate)
                if mid and mid not in seen:
                    seen.add(mid)
                    ordered_ids.append(mid)
        for (raw_mid,) in recent_rows:
            mid = _norm_id(raw_mid)
            if mid and mid not in seen:
                seen.add(mid)
                ordered_ids.append(mid)
            if len(ordered_ids) >= BACKFILL_MAX_REACTION_MESSAGES:
                break
        if ordered_ids:
            self._last_reaction_refresh = now
            self.sync_reactions_for_messages(ordered_ids[:BACKFILL_MAX_REACTION_MESSAGES])
