import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import Mock

from archive import MessageArchive, extract_message_content
from bridge import Channel


class FakeDecoder:
    @staticmethod
    def message_dict(raw, at_me=False):
        return {
            "msg_type": raw.get("type", 4),
            "from_type": raw.get("fromType", 1),
            "chat_type": raw.get("kind", 2),
            "content": raw.get("body", ""),
            "content_data": raw.get("content_data"),
            "from_id": raw.get("fromId", ""),
            "at_me": bool(at_me or raw.get("isAtMe")),
            "at_all": bool(raw.get("isAtAll")),
        }

    @staticmethod
    def is_thread_chat(info):
        return info.get("chatMode") == 2

    @staticmethod
    def extract_rich_text(rich):
        return rich.get("plain", "")


class ArchiveTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.now = 1_765_000_000
        self.client = Mock()
        self.client.get_chat_info.side_effect = lambda cid: {
            "name": {"100": "研发群", "200": "私密群", "300": "发布群"}.get(str(cid), f"群{cid}"),
            "chatMode": 1,
            "openChatId": f"oc_{cid}",
        }
        self.client.get_user_info.side_effect = lambda uid: {
            "name": {"12": "我自己", "34": "张三", "56": "李四"}.get(str(uid), "")
        }
        self.client.api.return_value = {"messages": {}}
        self.archive = MessageArchive(
            self.tmp.name,
            self.client,
            owner="12",
            decoders=FakeDecoder,
            region="feishu",
            clock=lambda: self.now,
            start_worker=False,
        )
        self.addCleanup(self.archive.close)

    def _query(self, sql, params=()):
        conn = sqlite3.connect(str(Path(self.tmp.name) / "archive.db"))
        try:
            return conn.execute(sql, params).fetchall()
        finally:
            conn.close()

    def test_disabled_by_default(self):
        stored = self.archive.ingest_message({
            "id": "1", "chatId": "100", "fromId": "34", "kind": 1, "body": "hi", "createTime": self.now,
        })
        self.assertFalse(stored)
        self.assertFalse((Path(self.tmp.name) / "archive.db").exists())

    def test_filtering_rules_context_and_loop_exclusion(self):
        self.archive.configure({
            "enabled": True,
            "mentions": True,
            "includeAll": False,
            "directMessages": True,
            "myReplies": True,
            "watchedChats": ["300"],
            "excludedChats": ["200"],
            "retentionDays": 30,
            "contextBefore": 2,
            "contextAfter": 1,
        })

        # Plain unrelated group chat message is skipped.
        self.assertFalse(self.archive.ingest_message({
            "id": "10", "chatId": "100", "fromId": "34", "kind": 2, "position": 10,
            "body": "闲聊一下", "createTime": self.now,
        }))

        # @all is skipped when includeAll is False.
        self.assertFalse(self.archive.ingest_message({
            "id": "11", "chatId": "100", "fromId": "34", "kind": 2, "position": 11,
            "isAtAll": True, "body": "@所有人 下午体检", "createTime": self.now + 1,
        }))

        # Excluded chat drops even direct @mentions and my own replies.
        self.assertFalse(self.archive.ingest_message({
            "id": "12", "chatId": "200", "fromId": "34", "kind": 2, "position": 1,
            "isAtMe": True, "body": "@你 薪酬沟通", "createTime": self.now + 2,
        }))

        # @mention captures message + contextBefore pulled via API.
        def api_side_effect(method, params):
            if method == "messages.PullMessagesByPositionsRequest" and params["chatId"] == "100":
                return {"messages": {
                    "9": {"id": "9", "chatId": "100", "fromId": "56", "kind": 2, "position": 11,
                          "body": "前文：发布完接口开始抖动", "createTime": self.now + 5},
                }}
            return {"messages": {}}

        self.client.api.side_effect = api_side_effect
        self.assertTrue(self.archive.ingest_message({
            "id": "13", "chatId": "100", "fromId": "34", "kind": 2, "position": 12,
            "isAtMe": True, "body": "接口超时了 https://example.com/pr/42", "createTime": self.now + 10,
        }))

        # Next 1 plain group message is captured as trailing context (contextAfter=1), second is dropped.
        self.assertTrue(self.archive.ingest_message({
            "id": "14", "chatId": "100", "fromId": "56", "kind": 2, "position": 13,
            "body": "补充：错误码 504", "createTime": self.now + 12,
        }))
        self.assertFalse(self.archive.ingest_message({
            "id": "15", "chatId": "100", "fromId": "56", "kind": 2, "position": 14,
            "body": "再下一句无关消息", "createTime": self.now + 15,
        }))

        # Outbound reply recorded by Lever is excluded to prevent self-loop.
        self.archive.record_sent("16")
        self.assertFalse(self.archive.ingest_message({
            "id": "16", "chatId": "100", "fromId": "12", "kind": 2, "position": 15,
            "body": "Lever 自动回发内容", "createTime": self.now + 16,
        }))

        # Watched chat captures plain message without mention.
        self.assertTrue(self.archive.ingest_message({
            "id": "20", "chatId": "300", "fromId": "34", "kind": 2, "position": 1,
            "body": "v1.2 已全量发布", "createTime": self.now + 20,
        }))

        rows = self._query("SELECT msg_id, sender_name, is_context_only, links_json FROM messages WHERE chat_id='100' ORDER BY created_at")
        self.assertEqual([(r[0], r[1], r[2]) for r in rows], [("9", "李四", 1), ("13", "张三", 0), ("14", "李四", 1)])
        self.assertEqual(json.loads(rows[1][3]), ["https://example.com/pr/42"])

    def test_watched_thread_tracks_owner_reply_and_followup(self):
        self.archive.configure({"enabled": True, "myReplies": True, "mentions": True, "directMessages": True, "contextBefore": 0})
        self.assertTrue(self.archive.ingest_message({
            "id": "50", "chatId": "100", "fromId": "12", "kind": 2,
            "threadId": "40", "threadMessageType": 2, "threadPosition": 2,
            "body": "好，我下午看一下这个问题", "createTime": self.now,
        }))
        # Later colleague reply in same thread without @mention is captured via watched_threads.
        self.assertTrue(self.archive.ingest_message({
            "id": "51", "chatId": "100", "fromId": "34", "kind": 2,
            "threadId": "40", "threadMessageType": 2, "threadPosition": 3,
            "body": "辛苦，已补充复现步骤", "createTime": self.now + 60,
        }))
        row = self._query(
            "SELECT triggers, signal_count, last_sender_is_me, my_last_reply_at, other_last_msg_at, app_link FROM threads WHERE thread_key='thread:100:40'"
        )[0]
        self.assertEqual(row[0], "my_reply,watched_thread")
        self.assertEqual(row[1], 2)
        self.assertEqual(row[2], 0)
        self.assertEqual(row[3], self.now)
        self.assertEqual(row[4], self.now + 60)
        self.assertEqual(row[5], "https://applink.feishu.cn/client/chat/open?openChatId=oc_100")

    def test_prune_and_channel_rpc_clear(self):
        self.archive.configure({"enabled": True, "directMessages": True, "retentionDays": 7, "contextBefore": 0})
        self.assertTrue(self.archive.ingest_message({
            "id": "60", "chatId": "500", "fromId": "34", "kind": 1,
            "body": "旧消息", "createTime": self.now - 6 * 86400,
        }))
        self.assertTrue(self.archive.ingest_message({
            "id": "61", "chatId": "500", "fromId": "34", "kind": 1,
            "body": "新消息", "createTime": self.now,
        }))
        # Advance clock by 2 days so msg 60 exceeds 7-day retention.
        self.now += 2 * 86400
        self.archive.configure({"enabled": True, "directMessages": True, "retentionDays": 7, "contextBefore": 0})
        ids = [r[0] for r in self._query("SELECT msg_id FROM messages ORDER BY msg_id")]
        self.assertEqual(ids, ["61"])

        channel = Channel(self.client, "12", FakeDecoder, archive=self.archive)
        self.assertEqual(channel.handle({"method": "clear_archive"}), {"status": "ok"})
        self.assertEqual(self._query("SELECT COUNT(*) FROM messages")[0][0], 0)
        self.assertEqual(self._query("SELECT COUNT(*) FROM threads")[0][0], 0)

    def test_clear_failure_rolls_back_and_is_reported(self):
        self.archive.configure({"enabled": True, "directMessages": True, "contextBefore": 0})
        self.assertTrue(self.archive.ingest_message({
            "id": "61", "chatId": "500", "fromId": "34", "kind": 1,
            "body": "保留消息", "createTime": self.now,
        }))
        self.archive._conn.execute("""
            CREATE TRIGGER fail_clear BEFORE DELETE ON threads
            BEGIN SELECT RAISE(ABORT, 'simulated error'); END
        """)
        with self.assertRaises(sqlite3.IntegrityError):
            self.archive.clear()
        self.assertEqual(self._query("SELECT msg_id FROM messages"), [("61",)])
        self.assertFalse(self.archive._conn.in_transaction)
        channel = Channel(self.client, "12", FakeDecoder, archive=None)
        self.assertEqual(channel.handle({"method": "clear_archive"}), {"status": "failed"})

    def test_card_content_extraction(self):
        decoded = {
            "msg_type": 14,
            "content": "",
            "content_data": {
                "title": "CI Failed",
                "elements": [{"text": "build #99 failed"}, {"url": "https://ci.example.com/99"}],
            },
        }
        text, links = extract_message_content(decoded, {}, FakeDecoder)
        self.assertIn("[卡片] CI Failed", text)
        self.assertIn("build #99 failed", text)
        self.assertEqual(links, ["https://ci.example.com/99"])

    def test_backfill_fetches_missed_messages(self):
        self.archive.configure({"enabled": True, "directMessages": True, "contextBefore": 0})
        self.archive.ingest_message({
            "id": "70", "chatId": "500", "fromId": "34", "kind": 1, "position": 5,
            "body": "在线消息", "createTime": self.now - 100,
        })

        def api_backfill(method, params):
            if method == "messages.PullMessagesByPositionsRequest" and params["chatId"] == "500":
                return {"messages": {
                    "71": {"id": "71", "chatId": "500", "fromId": "34", "kind": 1, "position": 6,
                           "body": "断线期间消息", "createTime": self.now - 10},
                }}
            return {"messages": {}}

        self.client.api.side_effect = api_backfill
        added = self.archive.run_backfill()
        self.assertEqual(added, 1)
        ids = [r[0] for r in self._query("SELECT msg_id FROM messages ORDER BY msg_id")]
        self.assertEqual(ids, ["70", "71"])
        # Re-running backfill is idempotent.
        self.assertEqual(self.archive.run_backfill(), 0)

    def test_quote_replies_in_group_and_dm_are_not_watched_as_threads(self):
        self.archive.configure({
            "enabled": True,
            "mentions": True,
            "directMessages": True,
            "myReplies": True,
            "contextBefore": 2,
            "contextAfter": 1,
        })
        api_calls = []

        def api_side_effect(method, params):
            api_calls.append((method, params))
            return {"messages": {}}

        self.client.api.side_effect = api_side_effect

        # Normal group quote-reply carries threadId=<quoted_msg_id> with threadMessageType=0.
        self.assertTrue(self.archive.ingest_message({
            "id": "102", "chatId": "100", "fromId": "34", "kind": 2, "position": 92,
            "rootId": "101", "parentId": "101", "threadId": "101", "threadMessageType": 0,
            "isAtMe": True, "body": "引用回复一下", "createTime": self.now,
        }))
        # Trailing context quote-reply right after a trigger in a normal group should still be captured.
        self.assertTrue(self.archive.ingest_message({
            "id": "103", "chatId": "100", "fromId": "56", "kind": 2, "position": 93,
            "rootId": "101", "parentId": "102", "threadId": "101", "threadMessageType": 0,
            "body": "补充一条引用回复", "createTime": self.now + 5,
        }))
        # DM quote-reply also carries threadId=<quoted_msg_id>.
        self.assertTrue(self.archive.ingest_message({
            "id": "202", "chatId": "500", "fromId": "34", "kind": 1, "position": 15,
            "rootId": "201", "parentId": "201", "threadId": "201", "threadMessageType": 0,
            "body": "私聊引用", "createTime": self.now + 10,
        }))

        self.assertEqual(self._query("SELECT chat_id, thread_id FROM watched_threads"), [])
        self.assertEqual(
            self._query("SELECT msg_id, thread_key, thread_id, parent_id, position FROM messages ORDER BY msg_id"),
            [
                ("102", "chat:100", "", "101", 92),
                ("103", "chat:100", "", "102", 93),
                ("202", "dm:500", "", "201", 15),
            ],
        )
        self.assertFalse(any(m == "thread.PullThreadMessagesByPositionsRequest" for m, _ in api_calls))

    def test_topic_group_root_and_followup_watched_thread(self):
        self.client.get_chat_info.side_effect = lambda cid: {
            "name": "话题群", "chatMode": 2, "openChatId": f"oc_{cid}",
        }
        self.archive.configure({"enabled": True, "mentions": True, "myReplies": True, "contextBefore": 0})

        # Topic root has threadMessageType=0 and threadPosition=-1.
        self.assertTrue(self.archive.ingest_message({
            "id": "301", "chatId": "600", "fromId": "34", "kind": 2, "position": 40,
            "threadId": "301", "threadMessageType": 0, "threadPosition": -1,
            "isAtMe": True, "body": "新开一个话题", "createTime": self.now,
        }))
        # Follow-up reply in the same topic without @mention has threadMessageType=0 and threadPosition=0.
        self.assertTrue(self.archive.ingest_message({
            "id": "302", "chatId": "600", "fromId": "56", "kind": 2, "position": 41,
            "rootId": "301", "parentId": "301", "threadId": "301", "threadMessageType": 0, "threadPosition": 0,
            "body": "跟进一条回复", "createTime": self.now + 10,
        }))

        self.assertEqual(self._query("SELECT chat_id, thread_id FROM watched_threads"), [("600", "301")])
        self.assertEqual(
            self._query("SELECT msg_id, thread_key, thread_id, position FROM messages ORDER BY msg_id"),
            [
                ("301", "thread:600:301", "301", -1),
                ("302", "thread:600:301", "301", 0),
            ],
        )

    def test_thread_backfill_validates_prunes_missing_and_skips_caught_up(self):
        self.client.get_chat_info.side_effect = lambda cid: {
            "name": "话题群" if str(cid) == "600" else "研发群",
            "chatMode": 2 if str(cid) == "600" else 1,
            "openChatId": f"oc_{cid}",
        }
        self.archive.configure({"enabled": True, "mentions": True, "myReplies": True, "contextBefore": 0})

        # 1. Real group thread with new replies on server (local max_pos=2, server lastMessagePosition=3).
        self.archive.ingest_message({
            "id": "50", "chatId": "100", "fromId": "12", "kind": 2,
            "threadId": "40", "threadMessageType": 2, "threadPosition": 2,
            "body": "我看一下", "createTime": self.now - 100,
        })
        # 2. Topic root with 0 replies on server (should stay watched, not pulled).
        self.archive.ingest_message({
            "id": "601", "chatId": "600", "fromId": "12", "kind": 2,
            "threadId": "601", "threadMessageType": 0, "threadPosition": -1,
            "body": "发个新话题", "createTime": self.now - 90,
        })
        # 3. Caught-up thread (local max_pos=5, server lastMessagePosition=5).
        self.archive.ingest_message({
            "id": "705", "chatId": "100", "fromId": "12", "kind": 2,
            "threadId": "700", "threadMessageType": 2, "threadPosition": 5,
            "body": "已同步", "createTime": self.now - 80,
        })
        # 4. Deleted / non-existent thread injected into watched_threads.
        conn = sqlite3.connect(str(Path(self.tmp.name) / "archive.db"))
        try:
            conn.execute(
                "INSERT INTO watched_threads(chat_id, thread_id, reason, updated_at, expires_at) VALUES(?,?,?,?,?)",
                ("100", "999", "mention", self.now - 70, self.now + 3600),
            )
            conn.commit()
        finally:
            conn.close()

        pulled_threads = []

        def api_side_effect(method, params):
            if method == "thread.PullThreadsByIDsRequest":
                return {
                    "threads": {
                        "40": {"id": "40", "channelId": "100", "lastMessagePosition": 3, "replyCount": 4},
                        "601": {"id": "601", "channelId": "600", "lastMessagePosition": -1, "replyCount": 0},
                        "700": {"id": "700", "channelId": "100", "lastMessagePosition": 5, "replyCount": 6},
                    }
                }
            if method == "thread.PullThreadMessagesByPositionsRequest":
                pulled_threads.append(params)
                return {"messages": {
                    "3": {
                        "id": "51", "chatId": "100", "fromId": "34", "kind": 2,
                        "threadId": "40", "threadMessageType": 2, "threadPosition": 3,
                        "body": "补拉到的回复", "createTime": self.now - 10,
                    }
                }}
            return {"messages": {}}

        self.client.api.side_effect = api_side_effect
        added = self.archive.run_backfill()
        self.assertEqual(added, 1)
        self.assertEqual(len(pulled_threads), 1)
        self.assertEqual(pulled_threads[0]["threadId"], "40")
        self.assertEqual(pulled_threads[0]["positions"], [3])
        self.assertEqual(pulled_threads[0]["direction"], 2)
        watched = sorted(self._query("SELECT chat_id, thread_id FROM watched_threads"))
        self.assertEqual(watched, [("100", "40"), ("100", "700"), ("600", "601")])

    def test_thread_backfill_prunes_on_missing_error_but_keeps_on_transient_error(self):
        self.archive.configure({"enabled": True, "myReplies": True, "contextBefore": 0})
        self.archive.ingest_message({
            "id": "50", "chatId": "100", "fromId": "12", "kind": 2,
            "threadId": "40", "threadMessageType": 2, "threadPosition": 2,
            "body": "我看一下", "createTime": self.now - 100,
        })

        # Transient error on PullThreadsByIDsRequest keeps watched_threads intact and skips thread pulls.
        def transient_err(method, params):
            if method == "thread.PullThreadsByIDsRequest":
                raise TimeoutError("network timeout")
            if method == "thread.PullThreadMessagesByPositionsRequest":
                self.fail("should not pull thread messages after metadata timeout")
            return {"messages": {}}

        self.client.api.side_effect = transient_err
        self.assertEqual(self.archive.run_backfill(), 0)
        self.assertEqual(self._query("SELECT thread_id FROM watched_threads"), [("40",)])

        # Direct PullThreadMessagesByPositionsRequest missing-thread error prunes watched_threads.
        def missing_err(method, params):
            if method == "thread.PullThreadsByIDsRequest":
                return {"messages": {}}  # Simulate mock/fallback path without metadata map.
            if method == "thread.PullThreadMessagesByPositionsRequest":
                raise RuntimeError("biz error: [mysql] failed to find thread / get empty thread")
            return {"messages": {}}

        self.client.api.side_effect = missing_err
        self.assertEqual(self.archive.run_backfill(), 0)
        self.assertEqual(self._query("SELECT thread_id FROM watched_threads"), [])

    def test_migration_cleans_legacy_invalid_watched_threads(self):
        db_path = Path(self.tmp.name) / "archive.db"
        self.archive.close()
        conn = sqlite3.connect(str(db_path))
        try:
            conn.executescript(
                """
                CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
                CREATE TABLE messages (
                    msg_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
                    chat_type TEXT NOT NULL DEFAULT 'group', thread_key TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '',
                    parent_id TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0,
                    sender_id TEXT NOT NULL DEFAULT '', sender_name TEXT NOT NULL DEFAULT '',
                    from_bot INTEGER NOT NULL DEFAULT 0, is_mine INTEGER NOT NULL DEFAULT 0,
                    is_at_me INTEGER NOT NULL DEFAULT 0, is_at_all INTEGER NOT NULL DEFAULT 0,
                    msg_type INTEGER NOT NULL DEFAULT 0, text TEXT NOT NULL DEFAULT '',
                    links_json TEXT NOT NULL DEFAULT '[]', app_link TEXT NOT NULL DEFAULT '',
                    trigger_reason TEXT NOT NULL DEFAULT '', is_context_only INTEGER NOT NULL DEFAULT 0,
                    created_at INTEGER NOT NULL DEFAULT 0, captured_at INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE threads (
                    thread_key TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
                    chat_type TEXT NOT NULL DEFAULT 'group', thread_id TEXT NOT NULL DEFAULT '',
                    title TEXT NOT NULL DEFAULT '', triggers TEXT NOT NULL DEFAULT '',
                    participants_json TEXT NOT NULL DEFAULT '[]', message_count INTEGER NOT NULL DEFAULT 0,
                    signal_count INTEGER NOT NULL DEFAULT 0, first_msg_at INTEGER NOT NULL DEFAULT 0,
                    last_msg_at INTEGER NOT NULL DEFAULT 0, last_msg_id TEXT NOT NULL DEFAULT '',
                    last_signal_at INTEGER NOT NULL DEFAULT 0, last_signal_id TEXT NOT NULL DEFAULT '',
                    last_sender_id TEXT NOT NULL DEFAULT '', last_sender_name TEXT NOT NULL DEFAULT '',
                    last_sender_is_me INTEGER NOT NULL DEFAULT 0, last_preview TEXT NOT NULL DEFAULT '',
                    my_last_reply_at INTEGER NOT NULL DEFAULT 0, other_last_msg_at INTEGER NOT NULL DEFAULT 0,
                    app_link TEXT NOT NULL DEFAULT '', updated_seq INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE watched_threads (
                    chat_id TEXT NOT NULL, thread_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
                    updated_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
                    PRIMARY KEY (chat_id, thread_id)
                );
                CREATE TABLE sent_messages (msg_id TEXT PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT 0);
                """
            )
            exp = self.now + 3600
            # Legacy DM fake thread watch -> must be deleted.
            conn.execute("INSERT INTO threads(thread_key, chat_id, chat_type, thread_id) VALUES('thread:1:11', '1', 'dm', '11')")
            conn.execute("INSERT INTO messages(msg_id, chat_id, chat_type, thread_key, thread_id, position) VALUES('12', '1', 'dm', 'thread:1:11', '11', 0)")
            conn.execute("INSERT INTO watched_threads VALUES('1', '11', 'my_reply', ?, ?)", (self.now, exp))
            # Legacy normal-group quote-reply fake watch (max pos=0) -> must be deleted.
            conn.execute("INSERT INTO threads(thread_key, chat_id, chat_type, thread_id) VALUES('thread:2:21', '2', 'group', '21')")
            conn.execute("INSERT INTO messages(msg_id, chat_id, chat_type, thread_key, thread_id, position) VALUES('22', '2', 'group', 'thread:2:21', '21', 0)")
            conn.execute("INSERT INTO watched_threads VALUES('2', '21', 'mention', ?, ?)", (self.now, exp))
            # Valid normal-group real thread watch (max pos > 0) -> must be kept.
            conn.execute("INSERT INTO threads(thread_key, chat_id, chat_type, thread_id) VALUES('thread:2:31', '2', 'group', '31')")
            conn.execute("INSERT INTO messages(msg_id, chat_id, chat_type, thread_key, thread_id, position) VALUES('32', '2', 'group', 'thread:2:31', '31', 4)")
            conn.execute("INSERT INTO watched_threads VALUES('2', '31', 'mention', ?, ?)", (self.now, exp))
            # Valid topic-group thread watch (max pos = -1) -> must be kept.
            conn.execute("INSERT INTO threads(thread_key, chat_id, chat_type, thread_id) VALUES('thread:3:41', '3', 'topic', '41')")
            conn.execute("INSERT INTO messages(msg_id, chat_id, chat_type, thread_key, thread_id, position) VALUES('41', '3', 'topic', 'thread:3:41', '41', -1)")
            conn.execute("INSERT INTO watched_threads VALUES('3', '41', 'mention', ?, ?)", (self.now, exp))
            conn.commit()
        finally:
            conn.close()

        reopened = MessageArchive(
            self.tmp.name, self.client, owner="12", decoders=FakeDecoder,
            region="feishu", clock=lambda: self.now, start_worker=False,
        )
        self.addCleanup(reopened.close)
        reopened.configure({"enabled": True, "contextBefore": 0})
        remaining = sorted(self._query("SELECT chat_id, thread_id FROM watched_threads"))
        self.assertEqual(remaining, [("2", "31"), ("3", "41")])

    def test_backfill_cooldown_persists_across_restarts(self):
        self.archive.configure({"enabled": True, "directMessages": True, "contextBefore": 0})
        self.archive.ingest_message({
            "id": "70", "chatId": "500", "fromId": "34", "kind": 1, "position": 5,
            "body": "在线消息", "createTime": self.now - 100,
        })
        self.client.api.reset_mock()

        self.archive.run_backfill(min_interval=120)
        first_calls = self.client.api.call_count
        self.assertGreater(first_calls, 0)

        # Simulate process restart 15 seconds later: backfill is throttled via persisted last_backfill_at.
        self.archive.close()
        self.now += 15
        restarted = MessageArchive(
            self.tmp.name, self.client, owner="12", decoders=FakeDecoder,
            region="feishu", clock=lambda: self.now, start_worker=False,
        )
        self.addCleanup(restarted.close)
        self.client.api.reset_mock()
        self.assertEqual(restarted.run_backfill(min_interval=120), 0)
        self.assertEqual(self.client.api.call_count, 0)

        # Once cooldown passes, backfill runs again.
        self.now += 120
        restarted.run_backfill(min_interval=120)
        self.assertGreater(self.client.api.call_count, 0)

    def test_reactions_clear_awaiting_me_and_waiting_on_and_handle_cancellation(self):
        self.archive.configure({"enabled": True, "directMessages": True, "myReplies": True, "contextBefore": 0})
        # 1. Colleague sends DM -> awaiting me.
        self.assertTrue(self.archive.ingest_message({
            "id": "801", "chatId": "500", "fromId": "34", "kind": 1, "position": 1,
            "body": "字段上线前帮再确认下", "createTime": self.now,
        }))
        row = self._query(
            "SELECT my_acked_latest_other, other_acked_latest_mine, last_reactions_json FROM threads WHERE thread_key='dm:500'"
        )[0]
        self.assertEqual((row[0], row[1], json.loads(row[2])), (0, 0, []))

        # 2. Owner reacts OK via PushReactions (cmd 27) -> clears awaiting_me.
        updated = self.archive.process_reaction_push({
            "messageReactions": [{
                "messageId": "801",
                "reactions": [{
                    "type": "OK",
                    "count": 1,
                    "chatterIds": ["12"],
                    "udpateTimes": {"12": self.now + 60},
                }],
            }],
        })
        self.assertEqual(updated, 1)
        row = self._query(
            "SELECT my_acked_latest_other, my_last_reaction_at, last_reaction_at, last_reactions_json FROM threads WHERE thread_key='dm:500'"
        )[0]
        self.assertEqual(row[0], 1)
        self.assertEqual(row[1], self.now + 60)
        self.assertEqual(row[2], self.now + 60)
        self.assertEqual(json.loads(row[3]), [{"type": "OK", "count": 1, "users": ["我"], "hasMine": True}])

        # 3. Colleague sends a NEW DM later -> awaiting_me becomes active again.
        self.assertTrue(self.archive.ingest_message({
            "id": "802", "chatId": "500", "fromId": "34", "kind": 1, "position": 2,
            "body": "另外顺便看下另一个接口", "createTime": self.now + 300,
        }))
        self.assertEqual(
            self._query("SELECT my_acked_latest_other FROM threads WHERE thread_key='dm:500'")[0][0],
            0,
        )

        # 4. Owner sends DM -> waiting_on others.
        self.assertTrue(self.archive.ingest_message({
            "id": "803", "chatId": "500", "fromId": "12", "kind": 1, "position": 3,
            "body": "风神数据集麻烦加一下 sub_skill 字段", "createTime": self.now + 600,
        }))
        self.assertEqual(
            self._query("SELECT last_sender_is_me, other_acked_latest_mine FROM threads WHERE thread_key='dm:500'")[0],
            (1, 0),
        )

        # 5. Self-reaction (e.g. Lever ack reaction OnIt) on own message MUST NOT clear waiting_on.
        self.archive.process_reaction_status({
            "userReactionStatus": [{
                "userId": "12", "messageId": "803", "reactionType": "OnIt",
                "isCancelled": False, "nanoUpdateTime": (self.now + 605) * 10**9,
            }],
        })
        self.assertEqual(
            self._query("SELECT other_acked_latest_mine, my_acked_latest_other FROM threads WHERE thread_key='dm:500'")[0],
            (0, 0),
        )

        # 6. Colleague reacts OK via PushReactionStatus (cmd 137) -> clears waiting_on.
        self.archive.process_reaction_status({
            "reactionStatusWithUsers": {
                "reactionStatus": {
                    "userId": "34", "messageId": "803", "reactionType": "OK",
                    "isCancelled": False, "nanoUpdateTime": (self.now + 1320) * 10**9,
                },
            },
        })
        row = self._query(
            "SELECT other_acked_latest_mine, other_last_reaction_at, last_reactions_json FROM threads WHERE thread_key='dm:500'"
        )[0]
        self.assertEqual(row[0], 1)
        self.assertEqual(row[1], self.now + 1320)
        summary_types = {item["type"]: item for item in json.loads(row[2])}
        self.assertIn("OK", summary_types)
        self.assertEqual(summary_types["OK"]["users"], ["张三"])
        self.assertFalse(summary_types["OK"]["hasMine"])

        # 7. Colleague cancels OK -> reverts waiting_on back to 0.
        self.archive.process_reaction_status({
            "userReactionStatus": [{
                "userId": "34", "messageId": "803", "reactionType": "OK",
                "isCancelled": True, "nanoUpdateTime": (self.now + 1330) * 10**9,
            }],
        })
        self.assertEqual(
            self._query("SELECT other_acked_latest_mine FROM threads WHERE thread_key='dm:500'")[0][0],
            0,
        )

    def test_group_mention_with_trailing_context_acked_by_my_reaction(self):
        self.archive.configure({"enabled": True, "mentions": True, "contextBefore": 0, "contextAfter": 1})
        self.assertTrue(self.archive.ingest_message({
            "id": "901", "chatId": "100", "fromId": "34", "kind": 2, "position": 10,
            "isAtMe": True, "body": "@我 团队 Plan 表格请确认", "createTime": self.now,
        }))
        # Trailing context message from someone else in the same group.
        self.assertTrue(self.archive.ingest_message({
            "id": "902", "chatId": "100", "fromId": "56", "kind": 2, "position": 11,
            "body": "我也填好了", "createTime": self.now + 30,
        }))
        # Owner + colleagues click Get on the @me signal message (901).
        self.archive.process_reaction_push({
            "messageReactions": [{
                "messageId": "901",
                "reactions": [{
                    "type": "Get",
                    "count": 3,
                    "userIds": ["12", "34", "56"],
                    "nanoUpdateTimes": {
                        "12": (self.now + 40) * 10**9,
                        "34": (self.now + 45) * 10**9,
                        "56": (self.now + 50) * 10**9,
                    },
                }],
            }],
        })
        row = self._query(
            "SELECT my_acked_latest_other, last_reactions_json FROM threads WHERE thread_key='chat:100'"
        )[0]
        self.assertEqual(row[0], 1)
        summary = json.loads(row[1])
        self.assertEqual(len(summary), 1)
        self.assertEqual(summary[0]["type"], "Get")
        self.assertEqual(summary[0]["count"], 3)
        self.assertTrue(summary[0]["hasMine"])
        self.assertEqual(summary[0]["users"], ["我", "张三", "李四"])

    def test_backfill_syncs_reactions_and_merges_self_reaction_status(self):
        self.archive.configure({"enabled": True, "directMessages": True, "contextBefore": 0})
        self.archive.ingest_message({
            "id": "950", "chatId": "500", "fromId": "34", "kind": 1, "position": 5,
            "body": "请确认一下这个需求", "createTime": self.now - 100,
        })

        def api_side_effect(method, params):
            if method == "reactions.PullReactionsRequest":
                # Simulate huge group / truncated chatterIds where owner only appears in selfReactionStatus.
                return {
                    "messageReactions": [{
                        "messageId": "950",
                        "reactions": [{
                            "type": "Get",
                            "count": 2,
                            "chatterIds": ["56"],
                            "udpateTimes": {"56": self.now - 60},
                        }],
                    }],
                    "selfReactionStatus": [{
                        "userId": "12",
                        "messageId": "950",
                        "reactionType": "Get",
                        "isCancelled": False,
                        "nanoUpdateTime": (self.now - 50) * 10**9,
                    }],
                }
            if method == "chatters.PullChattersByIdsRequest":
                return {
                    "chatters": {
                        "56": {"id": "56", "name": "朱雪彬"},
                        "12": {"id": "12", "name": "我自己"},
                    }
                }
            return {"messages": {}}

        self.client.api.side_effect = api_side_effect
        self.archive.run_backfill()
        row = self._query(
            "SELECT my_acked_latest_other, last_reactions_json FROM threads WHERE thread_key='dm:500'"
        )[0]
        self.assertEqual(row[0], 1)
        summary = json.loads(row[1])
        self.assertEqual(summary[0]["type"], "Get")
        self.assertEqual(summary[0]["count"], 2)
        self.assertTrue(summary[0]["hasMine"])
        self.assertIn("朱雪彬", summary[0]["users"])
        self.assertIn("我", summary[0]["users"])

    def test_migration_adds_reaction_columns_and_table_to_legacy_db(self):
        db_path = Path(self.tmp.name) / "archive.db"
        self.archive.close()
        conn = sqlite3.connect(str(db_path))
        try:
            conn.executescript(
                """
                CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
                CREATE TABLE messages (
                    msg_id TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
                    chat_type TEXT NOT NULL DEFAULT 'group', thread_key TEXT NOT NULL, thread_id TEXT NOT NULL DEFAULT '',
                    parent_id TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0,
                    sender_id TEXT NOT NULL DEFAULT '', sender_name TEXT NOT NULL DEFAULT '',
                    from_bot INTEGER NOT NULL DEFAULT 0, is_mine INTEGER NOT NULL DEFAULT 0,
                    is_at_me INTEGER NOT NULL DEFAULT 0, is_at_all INTEGER NOT NULL DEFAULT 0,
                    msg_type INTEGER NOT NULL DEFAULT 0, text TEXT NOT NULL DEFAULT '',
                    links_json TEXT NOT NULL DEFAULT '[]', app_link TEXT NOT NULL DEFAULT '',
                    trigger_reason TEXT NOT NULL DEFAULT '', is_context_only INTEGER NOT NULL DEFAULT 0,
                    created_at INTEGER NOT NULL DEFAULT 0, captured_at INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE threads (
                    thread_key TEXT PRIMARY KEY, chat_id TEXT NOT NULL, chat_name TEXT NOT NULL DEFAULT '',
                    chat_type TEXT NOT NULL DEFAULT 'group', thread_id TEXT NOT NULL DEFAULT '',
                    title TEXT NOT NULL DEFAULT '', triggers TEXT NOT NULL DEFAULT '',
                    participants_json TEXT NOT NULL DEFAULT '[]', message_count INTEGER NOT NULL DEFAULT 0,
                    signal_count INTEGER NOT NULL DEFAULT 0, first_msg_at INTEGER NOT NULL DEFAULT 0,
                    last_msg_at INTEGER NOT NULL DEFAULT 0, last_msg_id TEXT NOT NULL DEFAULT '',
                    last_signal_at INTEGER NOT NULL DEFAULT 0, last_signal_id TEXT NOT NULL DEFAULT '',
                    last_sender_id TEXT NOT NULL DEFAULT '', last_sender_name TEXT NOT NULL DEFAULT '',
                    last_sender_is_me INTEGER NOT NULL DEFAULT 0, last_preview TEXT NOT NULL DEFAULT '',
                    my_last_reply_at INTEGER NOT NULL DEFAULT 0, other_last_msg_at INTEGER NOT NULL DEFAULT 0,
                    app_link TEXT NOT NULL DEFAULT '', updated_seq INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE watched_threads (
                    chat_id TEXT NOT NULL, thread_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
                    updated_at INTEGER NOT NULL DEFAULT 0, expires_at INTEGER NOT NULL DEFAULT 0,
                    PRIMARY KEY (chat_id, thread_id)
                );
                CREATE TABLE sent_messages (msg_id TEXT PRIMARY KEY, created_at INTEGER NOT NULL DEFAULT 0);
                INSERT INTO messages(msg_id, chat_id, chat_type, thread_key, sender_id, sender_name, text, created_at)
                VALUES('777', '500', 'dm', 'dm:500', '34', '张三', '旧库里的消息', 1765000000);
                INSERT INTO threads(thread_key, chat_id, chat_type, last_msg_at, last_msg_id, other_last_msg_at)
                VALUES('dm:500', '500', 'dm', 1765000000, '777', 1765000000);
                """
            )
            conn.commit()
        finally:
            conn.close()

        reopened = MessageArchive(
            self.tmp.name, self.client, owner="12", decoders=FakeDecoder,
            region="feishu", clock=lambda: self.now, start_worker=False,
        )
        self.addCleanup(reopened.close)
        reopened.configure({"enabled": True, "contextBefore": 0})
        updated = reopened.process_reaction_push({
            "messageReactions": [{
                "messageId": "777",
                "reactions": [{"type": "OK", "count": 1, "chatterIds": ["12"], "udpateTimes": {"12": self.now}}],
            }]
        })
        self.assertEqual(updated, 1)
        self.assertEqual(
            self._query("SELECT my_acked_latest_other FROM threads WHERE thread_key='dm:500'")[0][0],
            1,
        )

    def test_close_prevents_db_reopen_and_clear_resets_backfill_flag(self):
        archive = MessageArchive(
            self.tmp.name, self.client, owner="12", decoders=FakeDecoder,
            region="feishu", clock=lambda: self.now, start_worker=False,
        )
        archive.configure({"enabled": True, "contextBefore": 0})
        archive.schedule_backfill()
        self.assertTrue(archive._backfill_scheduled)
        archive.clear()
        self.assertFalse(archive._backfill_scheduled)
        # Re-scheduling backfill after clear must succeed.
        archive.schedule_backfill()
        self.assertTrue(archive._backfill_scheduled)

        archive.close()
        self.assertIsNone(archive._conn)
        archive.record_sent("msg-after-close")
        self.assertIsNone(archive._conn)
        archive.configure({"enabled": True, "contextBefore": 0}, persist=False)
        self.assertIsNone(archive._conn)


if __name__ == "__main__":
    unittest.main()
