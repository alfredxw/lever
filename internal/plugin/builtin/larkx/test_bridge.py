import asyncio
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tempfile
import types
import unittest
from unittest.mock import Mock

from bridge import (
    Channel,
    GatewayHTTP,
    MAX_ATTACHMENTS,
    TYPE_POST,
    TYPE_TEXT,
    _split_mentions,
    _strip_explicit_at_tags,
    cache_chat_info,
    detect_image_extension,
    download_feishu_image,
    extract_message_images,
    fill_markdown_rich_text,
    fill_text_rich_text,
    install_full_push_decoder,
    install_reaction_push_hook,
    markdown_plain_text,
    prepare_reply,
    render_normalized_markdown,
)


class BootstrapTest(unittest.TestCase):
    @unittest.skipUnless(platform.system() in ("Darwin", "Linux") and
                         platform.machine() in ("arm64", "aarch64", "x86_64"), "POSIX installer target")
    def test_corrupt_download_can_be_retried_without_publishing_an_environment(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            package = root / "plugin"
            package.mkdir()
            for name in ("bridge", "uv.lock"):
                shutil.copy(Path(__file__).with_name(name), package / name)
            tools = root / "bin"
            tools.mkdir()
            curl = tools / "curl"
            curl.write_text("#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\nprintf corrupt > \"$2\"\n")
            curl.chmod(0o700)
            session, cache = root / "session", root / "runtime"
            session.mkdir()
            env = {"PATH": str(tools) + os.pathsep + os.defpath, "HOME": directory,
                   "LEVER_CHANNEL_HOME": str(session), "LEVER_CHANNEL_CACHE": str(cache)}
            for _ in range(2):
                result = subprocess.run([package / "bridge", "listen", "feishu"], env=env,
                                        text=True, capture_output=True, timeout=5)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual([json.loads(line) for line in result.stdout.splitlines()],
                                 [{"event": "connecting", "phase": "preparing"}, {"event": "dependency"}])
                self.assertEqual(list(cache.iterdir()), [])
                self.assertEqual(list(session.iterdir()), [])


class Decoder:
    @staticmethod
    def message_dict(raw):
        return {"msg_type": 4, "from_type": 1, "chat_type": raw["kind"], "content": raw["body"], "from_id": raw["fromId"]}

    @staticmethod
    def is_thread_chat(info):
        return info.get("chatMode") == 2


class BridgeTest(unittest.TestCase):
    def setUp(self):
        self.client = Mock()
        self.client.get_chat_info.return_value = {"chatMode": 1}
        self.client.send_message.return_value = "1009"
        self.channel = Channel(self.client, "12", Decoder)
        self.raw = {"id": "50", "chatId": "66", "fromId": "12", "kind": 2, "body": "/ai hi",
                    "position": 17, "threadId": "50", "threadMessageType": 0, "createTime": self.channel.started}
        self.react = Mock(return_value={"count": 1})
        self.client.api.side_effect = lambda method, params: (
            self.react(params) if method == "reactions.PutReactionRequest" else {"messages": {"50": self.raw}}
        )

    def request(self, method, **fields):
        return self.channel.handle({"method": method, "chat": "66", "message": "50", **fields})

    def test_only_fresh_owner_messages(self):
        pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started, "chat_id": "66", "msg_id": "50", "content": "/ai hi"}
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            asyncio.run(self.channel.incoming({**pushed, "from_id": "15"}))
            asyncio.run(self.channel.incoming({**pushed, "create_time": self.channel.started - 1}))
            self.client.api.assert_not_called()
            for overrides in [{"fromId": "15"}, {"originalSenderId": "15"}, {"isRemoved": True}, {"chatId": "77"}]:
                self.client.api.return_value = {"messages": {"50": {**self.raw, **overrides}}}
                self.client.api.side_effect = None
                asyncio.run(self.channel.incoming(pushed))
            self.assertEqual(output.getvalue(), "")
            self.client.api.return_value = {"messages": {"50": self.raw}}
            asyncio.run(self.channel.incoming(pushed))
            self.assertIn('"event":"message"', output.getvalue())

    def test_group_quote_is_not_a_thread(self):
        self.assertEqual(self.request("reply", text="direct")["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": "50", "parent_id": "50", "in_thread": False, "fallback": False})
        self.raw.update(parentId="45", rootId="42")
        self.assertEqual(self.request("reply", text="direct")["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": "42", "parent_id": "50", "in_thread": False, "fallback": False})
        self.assertEqual(self.request("reply", text="thread", thread="50")["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": "50", "parent_id": "50", "in_thread": True, "fallback": False})

    def test_no_quote_omits_parent_and_root_outside_threads(self):
        self.raw.update(parentId="45", rootId="42")
        self.assertEqual(self.request("reply", text="plain main", noQuote=True)["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": None, "parent_id": None, "in_thread": False, "fallback": False})
        # DM also respects noQuote=True.
        self.raw.update(kind=1)
        self.assertEqual(self.request("reply", text="plain dm", noQuote=True)["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": None, "parent_id": None, "in_thread": False, "fallback": False})
        # Existing thread MUST ignore noQuote so replies never escape the thread.
        self.raw.update(kind=2, threadId="40", threadMessageType=2)
        self.assertEqual(self.request("reply", text="still thread", thread="40", noQuote=True)["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.kwargs,
                         {"root_id": "40", "parent_id": "50", "in_thread": True, "fallback": False})

    def test_thread_cannot_escape_and_unknown_is_not_retried(self):
        self.raw.update(threadId="40", threadMessageType=2)
        self.assertEqual(self.request("reply", text="no")["status"], "failed")
        self.assertEqual(self.request("reply", thread="99", text="no")["status"], "failed")
        self.client.send_message.assert_not_called()
        self.client.send_message.return_value = None
        self.assertEqual(self.request("reply", thread="40", text="/ai output")["status"], "unknown")
        self.assertEqual(self.client.send_message.call_count, 1)
        self.assertFalse(self.client.send_message.call_args.args[0]["text"].startswith("/"))
        self.assertEqual(self.client.send_message.call_args.kwargs["parent_id"], "50")

    def test_topic_group_and_unknown_scope(self):
        self.client.get_chat_info.return_value = {"chatMode": 2, "name": "  产品研发群 \n "}
        origin = self.channel.origin(self.raw, "66")
        self.assertEqual(origin["thread"], "50")
        self.assertEqual(origin["chatName"], "产品研发群")
        reply = {**self.raw, "id": "51", "threadId": "50", "threadMessageType": 2}
        self.assertEqual(self.channel.origin(reply, "66")["chatName"], "产品研发群")
        self.client.get_chat_info.return_value = None
        self.assertIsNone(self.channel.origin(self.raw, "66"))

    def test_custom_reaction_only_on_original_command(self):
        self.assertEqual(self.request("react", reaction="DONE")["status"], "ok")
        self.react.assert_called_once_with({"messageId": "50", "reactionType": "DONE"})
        self.raw["fromId"] = "13"
        self.assertEqual(self.request("react", reaction="DONE")["status"], "failed")
        self.assertEqual(self.react.call_count, 1)

    def test_reaction_reuses_verified_push_without_another_lookup(self):
        pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                  "chat_id": "66", "msg_id": "50", "content": "/ai hi"}
        with contextlib.redirect_stdout(io.StringIO()) as output:
            asyncio.run(self.channel.incoming(pushed))
        self.assertEqual(json.loads(output.getvalue())["event"], "message")
        self.react.assert_not_called()
        self.assertEqual(self.request("react", chat="77", reaction="DONE")["status"], "failed")
        self.client.api.reset_mock()
        self.assertEqual(self.request("react", reaction="DONE")["status"], "ok")
        self.client.api.assert_called_once_with("reactions.PutReactionRequest", {"messageId": "50", "reactionType": "DONE"})
        self.client.get_chat_info.assert_called_once_with("66")
        self.raw["isRemoved"] = True
        self.assertEqual(self.request("react", reaction="DONE")["status"], "failed")
        self.react.assert_called_once()

    def test_reaction_receipt_reflects_gateway_result(self):
        self.react.return_value = {"count": 0}
        self.assertEqual(self.request("react", reaction="DONE")["status"], "unknown")
        self.react.side_effect = TimeoutError()
        self.assertEqual(self.request("react", reaction="DONE")["status"], "unknown")
        rejected = RuntimeError()
        rejected.response = Mock(status_code=400)
        self.react.side_effect = rejected
        self.assertEqual(self.request("react", reaction="INVALID")["status"], "failed")

    def test_managed_sdk_decodes_owner_and_replies_to_the_command_in_its_thread(self):
        try:
            from larkx.proto import compose, decoders, gateway, proto_pb2
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto"):
                raise
            self.skipTest("run with the plugin's managed interpreter to exercise the pinned SDK")
        channel = Channel(self.client, "12", decoders, compose)
        _, req_cls, _ = gateway.resolve_cmd("messages.PutMessageRequest")
        self.raw.update(type=4, chatType=2, fromType="USER", createTime=channel.started,
                        content=proto_pb2.TextContent(text="/ai hi").SerializeToString())
        sent = []

        def direct_gateway(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            if method == "reactions.PutReactionRequest":
                return self.react(params)
            self.assertEqual(method, "messages.PutMessageRequest")
            sent.append(params)
            return {"message": {"id": "911"}}

        self.client.api.side_effect = direct_gateway
        request = {"method": "reply", "chat": "66", "message": "50", "text": "answer"}
        for patch, want_root in [({}, "50"), ({"parentId": "45", "rootId": "42"}, "42"), ({"chatType": 1}, "50")]:
            sent.clear()
            saved = dict(self.raw)
            self.raw.update(patch)
            try:
                self.assertEqual(channel.handle(request), {"status": "ok", "remoteId": "911"})
            finally:
                self.raw = saved
            self.assertEqual(len(sent), 1)
            self.assertEqual((sent[0]["chatId"], sent[0]["rootId"], sent[0]["parentId"]), ("66", want_root, "50"))
            self.assertNotIn("isReplyInThread", sent[0])
            parsed = gateway.request_from_dict(req_cls, sent[0])
            self.assertEqual((parsed.type, parsed.content.richText.innerText), (4, "answer"))
        self.client.send_msg.assert_not_called()
        self.assertEqual(channel.handle({**request, "method": "react", "reaction": "DONE"})["status"], "ok")
        self.raw.update(type=2, content=proto_pb2.PostContent(text="/ai rich").SerializeToString())
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            asyncio.run(channel.incoming(decoders.message_dict(self.raw)))
        self.assertIn('"/ai rich"', output.getvalue())
        self.raw.update(threadId="40", threadMessageType=2)
        for info, in_thread in [({"chatMode": 1}, True), ({"type": 3}, False)]:
            self.client.get_chat_info.return_value = info
            def thread_gateway(method, params):
                if method == "messages.PullMessagesByIdsRequest":
                    return {"messages": {"50": self.raw}}
                self.assertEqual(method, "messages.PutMessageRequest")
                self.assertEqual((params["chatId"], params["rootId"], params["parentId"]), ("66", "40", "50"))
                self.assertEqual(params.get("isReplyInThread", False), in_thread)
                return {"message": {"id": "912"}}
            self.client.api.side_effect = thread_gateway
            self.assertEqual(channel.handle({**request, "thread": "40"}), {"status": "ok", "remoteId": "912"})
        self.raw["fromType"] = "BOT"
        self.assertEqual(channel.handle({**request, "thread": "40"})["status"], "failed")
        self.client.send_msg.assert_not_called()

    def test_context_is_bounded_to_thread_and_quote(self):
        self.raw.update(threadId="40", threadMessageType=2, threadPosition=7, parentId="45")

        def fetch(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {key: self.raw if key == "50" else {**self.raw, "id": key, "body": "quoted " + key} for key in params["messageIds"]}}
            self.assertEqual(params["positions"], [5, 6])
            self.assertEqual(params["threadId"], "40")
            return {"messages": {str(number): {**self.raw, "id": str(number), **patch} for number, patch in [
                (41, {"body": "related"}), (42, {"body": "other topic", "threadId": "123"}),
                (43, {"body": "other chat", "chatId": "77"}), (44, {"body": "future", "createTime": self.channel.started + 5}),
            ]}}

        self.client.api.side_effect = fetch
        context = self.request("context", limit=2)["text"]
        self.assertTrue(all(word in context for word in ("related", "quoted 40", "quoted 45")))
        self.assertFalse(any(word in context for word in ("other topic", "other chat", "future")))

    def test_history_failure_keeps_explicit_quote(self):
        self.raw["parentId"] = "45"

        def fetch(method, params):
            if method != "messages.PullMessagesByIdsRequest":
                raise TimeoutError()
            return {"messages": {key: self.raw if key == "50" else {**self.raw, "id": key, "body": "explicit quote"}
                                 for key in params["messageIds"]}}

        self.client.api.side_effect = fetch
        self.assertIn("explicit quote", self.request("context", limit=2)["text"])

    def test_pushed_raw_avoids_pull_and_reuses_cached_chat_and_context(self):
        fetch_chat = self.client.get_chat_info
        cache_chat_info(self.client)
        dm_raw = {**self.raw, "id": "51", "chatId": "88", "kind": 1, "parentId": "45"}
        dm_pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                     "chat_id": "88", "msg_id": "51", "content": "/ai hi", "_raw": dm_raw}
        with contextlib.redirect_stdout(io.StringIO()) as output:
            asyncio.run(self.channel.incoming(dm_pushed))
        self.assertEqual(json.loads(output.getvalue())["message"]["kind"], "dm")
        self.client.api.assert_not_called()
        fetch_chat.assert_not_called()
        self.assertEqual(self.channel.handle({"method": "react", "chat": "88", "message": "51", "reaction": "OK"})["status"], "ok")
        self.client.api.assert_called_once_with("reactions.PutReactionRequest", {"messageId": "51", "reactionType": "OK"})

        self.client.api.reset_mock()
        for overrides in [{"originalSenderId": "15"}, {"isRemoved": True}, {"status": 2}, {"fromType": "BOT"}]:
            bad = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                   "chat_id": "66", "msg_id": "50", "content": "/ai hi", "_raw": {**self.raw, **overrides}}
            with contextlib.redirect_stdout(io.StringIO()) as output:
                asyncio.run(self.channel.incoming(bad))
            self.assertEqual(output.getvalue(), "")
        self.client.api.assert_not_called()

        for msg_id in ("52", "53"):
            group_raw = {**self.raw, "id": msg_id}
            pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                      "chat_id": "66", "msg_id": msg_id, "content": "/ai hi", "_raw": group_raw}
            with contextlib.redirect_stdout(io.StringIO()) as output:
                asyncio.run(self.channel.incoming(pushed))
            self.assertEqual(json.loads(output.getvalue())["message"]["id"], msg_id)
        self.client.api.assert_not_called()
        fetch_chat.assert_called_once_with("66")

        def history_only(method, params):
            self.assertEqual(method, "messages.PullMessagesByPositionsRequest")
            return {"messages": {"16": {**self.raw, "id": "49", "body": "earlier"}}}

        self.client.api.side_effect = history_only
        ctx = self.channel.handle({"method": "context", "chat": "66", "message": "52", "limit": 1})
        self.assertEqual(ctx["status"], "ok")
        self.assertIn("earlier", ctx["text"])

        thread_raw = {**self.raw, "id": "54", "threadId": "40", "threadMessageType": 2, "parentId": "45"}
        thread_pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                         "chat_id": "66", "msg_id": "54", "content": "/ai hi", "_raw": thread_raw}
        self.client.api.reset_mock()
        with contextlib.redirect_stdout(io.StringIO()) as output:
            asyncio.run(self.channel.incoming(thread_pushed))
        self.assertEqual(json.loads(output.getvalue())["message"]["thread"], "40")
        self.client.api.assert_not_called()

    def test_group_reply_without_thread_mode_falls_back_to_server_lookup(self):
        ambiguous = {**self.raw, "parentId": "45", "threadId": "40", "threadMessageType": 0}
        pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                  "chat_id": "66", "msg_id": "50", "content": "/ai hi", "_raw": ambiguous}
        self.raw.update(parentId="45", threadId="40", threadMessageType=2)
        with contextlib.redirect_stdout(io.StringIO()) as output:
            asyncio.run(self.channel.incoming(pushed))
        self.assertEqual(json.loads(output.getvalue())["message"]["thread"], "40")
        self.client.api.assert_called_once_with("messages.PullMessagesByIdsRequest", {"messageIds": ["50"]})

    def test_context_falls_back_when_cached_position_missing(self):
        no_pos = {**self.raw, "position": 0}
        pushed = {"from_id": "12", "msg_type": 4, "create_time": self.channel.started,
                  "chat_id": "66", "msg_id": "50", "content": "/ai hi", "_raw": no_pos}
        with contextlib.redirect_stdout(io.StringIO()):
            asyncio.run(self.channel.incoming(pushed))
        self.client.api.reset_mock()
        seen = []

        def fetch(method, params):
            seen.append(method)
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            return {"messages": {"16": {**self.raw, "id": "49", "body": "prior"}}}

        self.client.api.side_effect = fetch
        ctx = self.request("context", limit=1)
        self.assertEqual(seen, ["messages.PullMessagesByIdsRequest", "messages.PullMessagesByPositionsRequest"])
        self.assertIn("prior", ctx["text"])

    def test_chat_info_cache_reuses_valid_entries_is_fail_closed_and_expires(self):
        now = [100.0]
        client = Mock()
        client.get_chat_info.side_effect = [{"chatMode": 1}, None, {}, {"chatMode": 2}, {"chatMode": 1}, {"chatMode": 2}]
        cache_chat_info(client, ttl=60, maxsize=2, clock=lambda: now[0])

        first = client.get_chat_info("66")
        first["chatMode"] = 99
        self.assertEqual(client.get_chat_info("66"), {"chatMode": 1})
        self.assertIsNone(client.get_chat_info("77"))
        self.assertEqual(client.get_chat_info("77"), {})
        self.assertEqual(client.get_chat_info("77"), {"chatMode": 2})

        now[0] += 61
        self.assertEqual(client.get_chat_info("66"), {"chatMode": 1})
        self.assertEqual(client.get_chat_info("88"), {"chatMode": 2})

    def test_gateway_http_pool_clears_idle_and_only_retries_safe_commands(self):
        class FakeConnError(Exception):
            pass

        fake_requests = types.SimpleNamespace(exceptions=types.SimpleNamespace(ConnectionError=FakeConnError))
        now = [10.0]
        clears = []
        session = Mock()
        http = GatewayHTTP(retry_commands=("25",), idle_seconds=25, clock=lambda: now[0],
                           session_factory=lambda: session, requests_module=fake_requests)
        http._clear_pool = lambda: clears.append(now[0])

        session.post.side_effect = ["r1", FakeConnError("stale"), "r2", FakeConnError("drop"), "r3"]
        self.assertEqual(http.post("https://example/gw", headers={"x-command": "25"}), "r1")
        self.assertEqual(http.post("https://example/gw", headers={"x-command": "25"}), "r2")
        self.assertEqual(len(clears), 1)
        with self.assertRaises(FakeConnError):
            http.post("https://example/gw", headers={"x-command": "5"})
        self.assertEqual(len(clears), 1)

        now[0] += 30
        self.assertEqual(http.post("https://example/gw", headers={"x-command": "25"}), "r3")
        self.assertEqual(len(clears), 2)

        session.post.side_effect = [FakeConnError("fresh-fail")]
        now[0] += 30
        with self.assertRaises(FakeConnError):
            http.post("https://example/gw", headers={"x-command": "25"})
        self.assertEqual(session.post.call_count, 6)

    def test_full_push_decoder_preserves_raw_and_thread_mode_on_sdk(self):
        try:
            if importlib.util.find_spec("larkx.protocol") is None:
                from larkx.proto import compose, decoders, gateway, proto_pb2
            else:
                from larkx.protocol.proto import decoders, gateway, proto_pb2
                compose = None
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto", "larkx.protocol"):
                raise
            self.skipTest("run with a larkx SDK interpreter to exercise full push decoding")
        original = decoders.push_messages
        try:
            self.assertTrue(install_full_push_decoder(decoders, gateway))
            channel = Channel(self.client, "12", decoders, compose)
            push_cls = gateway.resolve_type("messages.PushMessagesRequest")
            packet = push_cls()
            item = packet.messages["50"]
            item.id = "50"
            item.chatId = "66"
            item.fromId = "12"
            item.type = 4
            item.chatType = 2
            item.fromType = 1
            item.status = 1
            item.createTime = int(channel.started)
            item.position = 17
            item.threadId = "40"
            item.threadPosition = 7
            item.parentId = "45"
            item.rootId = "40"
            item.threadMessageType = 2
            item.content = proto_pb2.TextContent(text="/ai hi").SerializeToString()

            messages = decoders.push_messages(packet.SerializeToString())
            self.assertEqual(len(messages), 1)
            self.assertEqual(messages[0]["_raw"]["threadMessageType"], 2)

            self.client.api.reset_mock()
            with contextlib.redirect_stdout(io.StringIO()) as output:
                asyncio.run(channel.incoming(messages[0]))
            emitted = json.loads(output.getvalue())["message"]
            self.assertEqual((emitted["id"], emitted["thread"], emitted["parent"]), ("50", "40", "45"))
            self.client.api.assert_not_called()
        finally:
            decoders.push_messages = original

    def test_reaction_push_hook_captures_direct_ws_and_sid_packets(self):
        class FakeProto:
            def __init__(self):
                self.raw = b""

            def ParseFromString(self, data):
                self.raw = data

        class FakeDecoders:
            @staticmethod
            def protobuf_to_dict(obj):
                return json.loads(obj.raw.decode("utf-8"))

            @staticmethod
            def parse_ws_frame(raw):
                return {}, {"cmd": 27, "sid": "1", "payload": raw}

        class FakeGateway:
            @staticmethod
            def resolve_cmd(name):
                if name == "reactions.PushReactions":
                    return 27, FakeProto, FakeProto
                if name == "reactions.PushReactionStatus":
                    return 137, FakeProto, FakeProto
                if name == "improto.PullPacketsBySidsRequest":
                    return 6001, FakeProto, FakeProto
                raise ValueError(name)

        sid_payload = json.dumps({"userReactionStatus": [{"messageId": "99", "reactionType": "Get"}]}).encode("utf-8")
        push_payload = json.dumps({"messageReactions": [{"messageId": "88", "reactions": [{"type": "OK"}]}]}).encode("utf-8")
        decoders = FakeDecoders()
        client = Mock()
        client.api.return_value = {"packets": {"s1": {"cmd": 137, "payload": sid_payload}}}
        archive = Mock()
        self.assertTrue(install_reaction_push_hook(client, decoders, FakeGateway, archive))

        # Direct WS frame for PushReactions (cmd 27).
        _, packet = decoders.parse_ws_frame(push_payload)
        self.assertEqual(packet["cmd"], 27)
        archive.enqueue_reaction_push.assert_called_once_with(
            {"messageReactions": [{"messageId": "88", "reactions": [{"type": "OK"}]}]}
        )

        # PullPacketsBySidsRequest response containing PushReactionStatus (cmd 137).
        resp = client.api("improto.PullPacketsBySidsRequest", {"sids": ["s1"]})
        self.assertIn("packets", resp)
        archive.enqueue_reaction_status.assert_called_once_with(
            {"userReactionStatus": [{"messageId": "99", "reactionType": "Get"}]}
        )

    def test_reaction_push_hook_decodes_real_sdk_protobufs(self):
        try:
            if importlib.util.find_spec("larkx.protocol") is None:
                from larkx.proto import decoders, gateway
            else:
                from larkx.protocol.proto import decoders, gateway
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto", "larkx.protocol"):
                raise
            self.skipTest("run with a larkx SDK interpreter to exercise protobuf reaction decoding")
        push_cls = gateway.resolve_type("reactions.PushReactions")
        status_cls = gateway.resolve_type("reactions.PushReactionStatus")
        push_pkt = push_cls()
        mr = push_pkt.messageReactions.add()
        mr.messageId = "501"
        r = mr.reactions.add()
        r.type = "OK"
        r.count = 1
        r.chatterIds.append("12")

        status_pkt = status_cls()
        st = status_pkt.userReactionStatus.add()
        st.userId = "34"
        st.messageId = "502"
        st.reactionType = "Get"
        st.isCancelled = False

        original_parse = decoders.parse_ws_frame
        try:
            decoders.parse_ws_frame = lambda raw: ({}, {"cmd": 27, "sid": "1", "payload": raw})
            client = Mock()
            client.api.return_value = {"packets": {"p1": {"cmd": 137, "payload": status_pkt.SerializeToString()}}}
            archive = Mock()
            self.assertTrue(install_reaction_push_hook(client, decoders, gateway, archive))

            decoders.parse_ws_frame(push_pkt.SerializeToString())
            archive.enqueue_reaction_push.assert_called_once()
            push_arg = archive.enqueue_reaction_push.call_args.args[0]
            self.assertEqual(push_arg["messageReactions"][0]["messageId"], "501")
            self.assertEqual(push_arg["messageReactions"][0]["reactions"][0]["type"], "OK")

            client.api("improto.PullPacketsBySidsRequest", {"sids": ["p1"]})
            archive.enqueue_reaction_status.assert_called_once()
            status_arg = archive.enqueue_reaction_status.call_args.args[0]
            self.assertEqual(status_arg["userReactionStatus"][0]["messageId"], "502")
            self.assertEqual(status_arg["userReactionStatus"][0]["reactionType"], "Get")
        finally:
            decoders.parse_ws_frame = original_parse

    def test_reply_detects_markdown_and_guards_hidden_slash_prefix(self):
        plain = "检查了 local_cache_dir 和 callback_url，2 * 3 * 4 = 24，见 https://example.com。\n\n—— AI · Agent"
        self.assertEqual(self.request("reply", text=plain)["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "text", "text": plain})

        md = "## 结论\n\n- [x] 修复 `bridge.py`\n- [ ] 补充测试\n\n| 列A | 列B |\n| --- | --- |\n| `a | b` | **ok** |"
        self.assertEqual(self.request("reply", text=md)["status"], "ok")
        sent = self.client.send_message.call_args.args[0]
        self.assertEqual(sent["kind"], "markdown")
        self.assertIn("☑ 修复 `bridge.py`", sent["text"])
        self.assertIn("☐ 补充测试", sent["text"])
        self.assertIn("- **列A**：`a | b` ｜ **列B**：**ok**", sent["text"])
        self.assertNotIn("| --- |", sent["text"])

        for hidden_slash in ("**/ai** 说明", "`/ai` 说明", "[/ai](https://example.com)", "[/ai](github.com/alfredxw/lever)",
                             "# /ai 标题", "> /ai 引用", "```bash\n/ai run\n```", "---\n\n/ai hello", "```bash\n\n```\n/ai"):
            text, blocks, use_md = prepare_reply(hidden_slash)
            self.assertTrue(use_md, hidden_slash)
            self.assertFalse(text.lstrip().startswith("/"), hidden_slash)
            self.assertFalse(markdown_plain_text(blocks).lstrip().startswith("/"), hidden_slash)
            self.assertTrue(render_normalized_markdown(blocks).startswith("AI ·"), hidden_slash)

        # Degenerate markdown with no visible blocks falls back to plain text.
        for degenerate in ("---", ">\n>   "):
            _, _, use_md = prepare_reply(degenerate)
            self.assertFalse(use_md, degenerate)

    def test_schemeless_markdown_links_and_non_web_targets(self):
        # Local file links, unsafe schemes, emails, and bare domains in the body stay plain text.
        for plain in (
            "见 [bridge.py](bridge.py) 和 [bridge.py](bridge.py#L10-L20)",
            "查看 [README.md](README.md) 与 [install.sh](install.sh) 与 [lib.so](lib.so)",
            "文件 [bridge.py](internal/plugin/builtin/larkx/bridge.py) 和 [App.tsx](App.tsx)",
            "协议 [notes](file:///tmp/notes.md)、[xss](javascript:alert(1))、[mail](mailto:a@example.com)、[e](user@example.org)",
            "空链接 [bad](https://) 与数组 arr[i](arg)",
            "正文裸域名 github.com/alfredxw/lever 和 user.id 不自动转链接",
        ):
            with self.subTest(plain=plain):
                self.assertEqual(self.request("reply", text=plain)["status"], "ok")
                self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "text", "text": plain})

        # Valid scheme-less web links in Markdown syntax normalize to https:// while preserving inline styling.
        for raw, rendered, fallback in [
            ("[Lever](github.com/alfredxw/lever)",
             "[Lever](https://github.com/alfredxw/lever)",
             "Lever (https://github.com/alfredxw/lever)"),
            ("[Lever](//github.com/alfredxw/lever)",
             "[Lever](https://github.com/alfredxw/lever)",
             "Lever (https://github.com/alfredxw/lever)"),
            ("[Lever](<github.com/alfredxw/lever>)",
             "[Lever](https://github.com/alfredxw/lever)",
             "Lever (https://github.com/alfredxw/lever)"),
            ("[Lever]( github.com/alfredxw/lever 'Lever' )",
             "[Lever](https://github.com/alfredxw/lever)",
             "Lever (https://github.com/alfredxw/lever)"),
            ("[[Lever](github.com/alfredxw/lever)]",
             "[[Lever](https://github.com/alfredxw/lever)]",
             "[Lever (https://github.com/alfredxw/lever)]"),
            ("[Wiki](en.wikipedia.org/wiki/Foo_(bar))",
             "[Wiki](https://en.wikipedia.org/wiki/Foo_(bar))",
             "Wiki (https://en.wikipedia.org/wiki/Foo_(bar))"),
            ("[Notion](notion.so/my-page) 与 [uv](astral.sh/uv) 与 [内网](docs.example.lan/guide)",
             "[Notion](https://notion.so/my-page) 与 [uv](https://astral.sh/uv) 与 [内网](https://docs.example.lan/guide)",
             "Notion (https://notion.so/my-page) 与 uv (https://astral.sh/uv) 与 内网 (https://docs.example.lan/guide)"),
            ("[中文](例子.测试/使用说明)",
             "[中文](https://例子.测试/使用说明)",
             "中文 (https://例子.测试/使用说明)"),
            ("查看 [**bridge.py**](bridge.py)",
             "查看 [**bridge.py**](bridge.py)",
             "查看 [bridge.py](bridge.py)"),
        ]:
            with self.subTest(raw=raw):
                text, blocks, use_md = prepare_reply(raw)
                self.assertTrue(use_md)
                self.assertEqual(render_normalized_markdown(blocks), rendered)
                self.assertEqual(markdown_plain_text(blocks), fallback)

    def test_reply_suffix_preserves_plain_text_and_formats_custom_markdown(self):
        for suffix, tail in [
            ("", ""),
            ("   ", ""),
            ("收到 👍", "\n\n—— 收到 👍"),
            ("Lever v1.2.3", "\n\n—— Lever v1.2.3"),
            ("Powered by node.js", "\n\n—— Powered by node.js"),
            ("hello.world", "\n\n—— hello.world"),
            ("AI助手.已审核", "\n\n—— AI助手.已审核"),
            ("john.co@example.com", "\n\n—— john.co@example.com"),
            ("my-site.com_test", "\n\n—— my-site.com_test"),
            ("bridge.py", "\n\n—— bridge.py"),
            ("github.com:999999", "\n\n—— github.com:999999"),
        ]:
            with self.subTest(suffix=suffix):
                self.assertEqual(self.request("reply", text="完成", signature=suffix)["status"], "ok")
                self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "text", "text": "完成" + tail})

        url = "https://example.com/docs"
        docs = "https://例子.测试/使用说明"
        lever = "github.com/alfredxw/lever"
        for suffix, rendered in [
            (url, "—— " + url),
            (f"`{docs}` 和 **{docs}**。", f"—— `{docs}` 和 **[{docs}]({docs})**。"),
            (f"—— **📚 [文档]({url})**", f"—— **📚 [文档]({url})**"),
            (f"> 签名\r\n> [文档]({url})", f"——\n\n> 签名\n> [文档]({url})"),
            (f"[Lever]({lever})", f"—— [Lever](https://{lever})"),
            (lever, f"—— [{lever}](https://{lever})"),
            (f"访问{lever}。", f"—— 访问[{lever}](https://{lever})。"),
            (f"`{lever}` 和 **{lever}**。", f"—— `{lever}` 和 **[{lever}](https://{lever})**。"),
            (f"[{lever}]", f"—— [[{lever}](https://{lever})]"),
            ("www.example.com", "—— [www.example.com](https://www.example.com)"),
            ("notion.so/my-page", "—— [notion.so/my-page](https://notion.so/my-page)"),
        ]:
            with self.subTest(suffix=suffix):
                self.assertEqual(self.request("reply", text="完成", signature=suffix)["status"], "ok")
                self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "markdown", "text": "完成\n\n" + rendered})
        self.assertEqual(self.request("reply", text="", signature=url)["status"], "failed")

    def test_managed_sdk_encodes_reply_suffix_as_a_separate_clickable_link(self):
        try:
            from larkx.proto import compose, gateway
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto"):
                raise
            self.skipTest("run with the managed SDK to verify native reply links")
        self.channel.compose = compose
        _, request_cls, _ = gateway.resolve_cmd("messages.PutMessageRequest")
        E = gateway._lark_all().entities.RichTextElement
        self.client.api.side_effect = lambda method, params: (
            {"messages": {"50": self.raw}} if method == "messages.PullMessagesByIdsRequest" else {"message": {"id": "920"}}
        )
        url = "https://github.com/alfredxw/lever"
        bare = "github.com/alfredxw/lever"
        docs = "https://例子.测试/使用说明"
        for body, suffix, label, href in [
            ("收到", f"[Lever]({url})", "Lever", url),
            ("收到", f"[Lever]({bare})", "Lever", url),
            ("收到", bare, bare, url),
            ("```py\nprint(1)", f"—— [Lever]({url})", "Lever", url),
            ("收到", docs, docs, docs),
        ]:
            with self.subTest(body=body, suffix=suffix):
                self.assertEqual(self.request("reply", text=body, thread="50", signature=suffix)["remoteId"], "920")
                method, data = self.client.api.call_args.args
                self.assertEqual(method, "messages.PutMessageRequest")
                request = gateway.request_from_dict(request_cls, data)
                self.assertEqual((request.type, request.rootId, request.parentId), (TYPE_POST, "50", "50"))
                rich = request.content.richText
                elements = rich.elements.dictionary
                footer = elements[elements[rich.elementIds[0]].childIds[-1]]
                prefix, anchor = [elements[item] for item in footer.childIds]
                self.assertEqual((prefix.tag, anchor.tag), (E.TEXT, E.A))
                self.assertEqual(E.TextProperty.FromString(prefix.property).content, "—— ")
                link = E.AnchorProperty.FromString(anchor.property)
                self.assertEqual((link.content, link.href, link.isCustom), (label, href, label != href))
                self.assertTrue(rich.innerText.endswith("\n—— " + label), rich.innerText)

    def test_managed_sdk_sends_markdown_post_and_falls_back_only_on_4xx(self):
        try:
            from larkx.proto import compose, decoders, gateway, proto_pb2
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto"):
                raise
            self.skipTest("run with the plugin's managed interpreter to exercise markdown rich text")

        channel = Channel(self.client, "12", decoders, compose)
        self.raw.update(type=4, chatType=2, fromType="USER", createTime=channel.started,
                        content=proto_pb2.TextContent(text="/ai hi").SerializeToString())
        L = gateway._lark_all()
        E = L.entities.RichTextElement
        _, req_cls, _ = gateway.resolve_cmd("messages.PutMessageRequest")

        md = (
            "## **结果汇总**\r\n\r\n"
            "***粗斜*** **加粗** __加粗2__ *斜体* _斜体2_ 保留 local_cache_dir 与 2 * 3 * 4\r\n"
            "行内 `code` 与 ``code ` tick``，**[文档](https://b.com)**、[**文档2**](https://c.com)、"
            "[`bridge.py`](https://d.com)、[Wiki](https://en.wikipedia.org/wiki/Foo_(bar))、"
            "![图](https://e.com/a.png)、(见 HTTPS://KIRO.DEV/docs/skills。)\r\n\r\n"
            "> 引用第一行\r\n> 引用第二行\r\n>\r\n> 引用第二段\r\n\r\n"
            "- [x] 已完成\r\n- [ ] 待办\r\n  补充说明\r\n\r\n"
            "3. 第三步\r\n4. 第四步\r\n\r\n"
            "| 文件 | 改动 |\r\n| --- | --- |\r\n| `bridge.py` | 支持 `a | b` |\r\n\r\n"
            "```text\r\nlog_id: 123\r\n\r\n  error: oops\r\n```\r\n\r\n"
            "```ts\r\nconst x: number = 1;\r\n```\r\n\r\n"
            "````markdown\r\n```py\r\nprint(1)\r\n```\r\n````\r\n\r\n"
            "—— AI · Agent"
        )

        captured = []

        def gateway_ok(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            self.assertEqual(method, "messages.PutMessageRequest")
            captured.append(params)
            return {"message": {"id": "920"}}

        self.client.api.side_effect = gateway_ok
        # 1. Direct reply sends TYPE_POST via PutMessageRequest quoting the command without isReplyInThread.
        res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": md})
        self.assertEqual(res, {"status": "ok", "remoteId": "920"})
        self.client.send_msg.assert_not_called()
        self.assertEqual(len(captured), 1)
        self.assertEqual((captured[0]["chatId"], captured[0]["rootId"], captured[0]["parentId"]), ("66", "50", "50"))
        self.assertNotIn("isReplyInThread", captured[0])
        rt_req = gateway.request_from_dict(req_cls, captured[0])
        self.assertEqual(rt_req.type, TYPE_POST)
        self.assertEqual(rt_req.content.richText.version, 1)
        self.assertTrue(rt_req.content.richText.innerText.strip())
        d = rt_req.content.richText.elements.dictionary
        self.assertEqual(sorted(d.keys(), key=int), [str(i + 1) for i in range(len(d))])
        self.assertTrue(all(d[k].HasField("property") for k in d))
        self.assertNotIn(30, {d[k].tag for k in d})  # CODE(30) never emitted
        self.assertNotIn(31, {d[k].tag for k in d})  # legacy CODE_BLOCK(31) never emitted
        # Verify CodeBlockV2 nodes are wrapped in P(3) under DOCS(22) with proper V2 languages and lines.
        docs = d[rt_req.content.richText.elementIds[0]]
        cb_ids = [k for k in sorted(d, key=int) if d[k].tag == 37]
        for cb_id in cb_ids:
            parents = [pk for pk, pel in d.items() if cb_id in pel.childIds]
            self.assertEqual(len(parents), 1)
            self.assertEqual(d[parents[0]].tag, 3)
            self.assertIn(parents[0], docs.childIds)
        code_blocks = [E.CodeBlockV2Property.FromString(d[k].property) for k in cb_ids]
        self.assertEqual(
            [
                (
                    cb.language,
                    cb.wordWrap,
                    cb.version,
                    [[(c.content, c.type) for c in line.contents] for line in cb.contents],
                )
                for cb in code_blocks
            ],
            [
                (0, True, 0, [[("log_id: 123", 0)], [], [("  error: oops", 0)]]),
                (64, True, 0, [[("const x: number = 1;", 0)]]),
                (40, True, 0, [[("```py", 0)], [("print(1)", 0)], [("```", 0)]]),
            ],
        )
        # Verify links (custom anchors + bare URL with uppercase scheme and trimmed CJK punct).
        anchors = [(E.AnchorProperty.FromString(d[k].property), dict(d[k].style))
                   for k in sorted(d, key=int) if d[k].tag == 6]
        self.assertEqual([(a.href, a.content, a.isCustom, a.scene, st) for a, st in anchors], [
            ("https://b.com", "文档", True, 3, {"fontWeight": "bold"}),
            ("https://c.com", "文档2", True, 3, {"fontWeight": "bold"}),
            ("https://d.com", "bridge.py", True, 3, {}),
            ("https://en.wikipedia.org/wiki/Foo_(bar)", "Wiki", True, 3, {}),
            ("https://e.com/a.png", "图", True, 3, {}),
            ("HTTPS://KIRO.DEV/docs/skills", "HTTPS://KIRO.DEV/docs/skills", False, 0, {}),
        ])
        # Verify bold/italic styling and untouched identifiers.
        text_leaves = [(E.TextProperty.FromString(d[k].property).content, dict(d[k].style))
                       for k in sorted(d, key=int) if d[k].tag == 1]
        self.assertIn(("结果汇总", {"fontWeight": "bold"}), text_leaves)
        self.assertIn(("粗斜", {"fontWeight": "bold", "fontStyle": "italic"}), text_leaves)
        self.assertIn(("加粗", {"fontWeight": "bold"}), text_leaves)
        self.assertIn(("加粗2", {"fontWeight": "bold"}), text_leaves)
        self.assertIn(("斜体", {"fontStyle": "italic"}), text_leaves)
        self.assertIn(("斜体2", {"fontStyle": "italic"}), text_leaves)
        self.assertTrue(any("local_cache_dir" in s and not st for s, st in text_leaves))
        self.assertTrue(any("code ` tick" in s and not st for s, st in text_leaves))
        # Verify roundtrip decoding via SDK decoders and context() extraction without "[富文本] ".
        def as_post_content(rich_text):
            post = proto_pb2.PostContent()
            post.richText.ParseFromString(rich_text.SerializeToString())
            return post.SerializeToString()

        post_raw = {**self.raw, "id": "920", "type": 2, "content": as_post_content(rt_req.content.richText)}
        decoded = decoders.message_dict(post_raw)
        extracted = channel.message_text(decoded)
        self.assertIn("结果汇总", extracted)
        self.assertIn("- ☑ 已完成", extracted)
        self.assertIn("1. 第三步", extracted)
        self.assertIn("文件：bridge.py", extracted)
        self.assertIn("log_id: 123", extracted)
        self.assertIn("const x: number = 1;", extracted)
        self.assertFalse(extracted.startswith("[富文本]"))

        # 2. Hidden slash inside Markdown never triggers origin() when echoed back as POST.
        # First confirm an unguarded POST starting with /ai WOULD trigger origin().
        unguarded_req = compose.message_request("66", markdown="**/ai** 说明")
        unguarded_echo = {**self.raw, "id": "924", "type": 2, "content": as_post_content(unguarded_req.content.richText)}
        self.assertIsNotNone(channel.origin(unguarded_echo, "66"))
        for slash_md in ("**/ai** 说明", "# /ai 标题", "`/ai` 说明", "> /ai 引用", "```bash\n/ai\n```"):
            _, blocks, use_md = prepare_reply(slash_md)
            self.assertTrue(use_md)
            req = compose.message_request("66", text="")
            req.type = TYPE_POST
            req.content.richText.Clear()
            self.assertTrue(fill_markdown_rich_text(req.content.richText, blocks, E))
            echo = {**self.raw, "id": "925", "type": 2, "content": as_post_content(req.content.richText)}
            self.assertIsNone(channel.origin(echo, "66"), slash_md)

        # 3. Thread reply sends TYPE_POST with rootId/parentId and proper isReplyInThread.
        self.raw.update(threadId="40", threadMessageType=2)
        for info, in_thread in [({"chatMode": 1}, True), ({"type": 3}, False)]:
            captured.clear()
            self.client.get_chat_info.return_value = info
            res = channel.handle({"method": "reply", "chat": "66", "message": "50", "thread": "40", "text": "**ok**"})
            self.assertEqual(res, {"status": "ok", "remoteId": "920"})
            self.assertEqual((captured[0]["chatId"], captured[0]["rootId"], captured[0]["parentId"]), ("66", "40", "50"))
            self.assertEqual(captured[0].get("isReplyInThread", False), in_thread)
            self.assertEqual(gateway.request_from_dict(req_cls, captured[0]).type, TYPE_POST)

        # 4. Explicit HTTP 400 on direct TYPE_POST falls back once to quoted plain text; 5xx returns unknown without retry.
        self.raw.update(threadId="50", threadMessageType=0, parentId="45", rootId="42")
        self.client.get_chat_info.return_value = {"chatMode": 1}
        self.client.send_msg.reset_mock()
        direct_attempts = []

        def reject_direct_post(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            parsed = gateway.request_from_dict(req_cls, params)
            direct_attempts.append((parsed.type, parsed.rootId, parsed.parentId, "isReplyInThread" in params, parsed.content.richText.innerText))
            if parsed.type == TYPE_POST:
                err = RuntimeError("bad rich text")
                err.response = Mock(status_code=400)
                raise err
            return {"message": {"id": "921"}}

        self.client.api.side_effect = reject_direct_post
        res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": "**bold**"})
        self.assertEqual(res, {"status": "ok", "remoteId": "921"})
        self.assertEqual(direct_attempts, [
            (TYPE_POST, "42", "50", False, "bold"),
            (4, "42", "50", False, "**bold**"),
        ])

        self.raw.pop("parentId", None)
        self.raw.pop("rootId", None)
        for sig, want in [
            ("[Lever](https://github.com/alfredxw/lever)", "完成\n\n—— Lever (https://github.com/alfredxw/lever)"),
            ("[Lever](github.com/alfredxw/lever)", "完成\n\n—— Lever (https://github.com/alfredxw/lever)"),
            ("github.com/alfredxw/lever", "完成\n\n—— https://github.com/alfredxw/lever"),
        ]:
            direct_attempts.clear()
            res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": "完成", "signature": sig})
            self.assertEqual(res, {"status": "ok", "remoteId": "921"})
            self.assertEqual([(t, r, p, flag) for t, r, p, flag, _ in direct_attempts], [
                (TYPE_POST, "50", "50", False),
                (4, "50", "50", False),
            ])
            self.assertEqual(direct_attempts[1][4], want)
        self.client.send_msg.assert_not_called()

        fail_500_calls = []

        def fail_500(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            fail_500_calls.append(params)
            err = RuntimeError("server error")
            err.response = Mock(status_code=502)
            raise err

        self.client.api.side_effect = fail_500
        res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": "**bold**"})
        self.assertEqual(res, {"status": "unknown"})
        self.assertEqual(len(fail_500_calls), 1)
        self.client.send_msg.assert_not_called()

        # 5. Thread HTTP 400 falls back to threaded plain text (TYPE_TEXT=4) preserving rootId/parentId/isReplyInThread.
        self.raw.update(threadId="40", threadMessageType=2)
        self.client.get_chat_info.return_value = {"chatMode": 1}
        thread_types = []

        def reject_post_accept_text(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            parsed = gateway.request_from_dict(req_cls, params)
            thread_types.append((parsed.type, parsed.rootId, parsed.parentId, params.get("isReplyInThread", False)))
            if parsed.type == TYPE_POST:
                err = RuntimeError("bad rich text")
                err.response = Mock(status_code=400)
                raise err
            return {"message": {"id": "922"}}

        self.client.api.side_effect = reject_post_accept_text
        self.assertEqual(channel.handle({"method": "reply", "chat": "66", "message": "50", "thread": "40", "text": "**bold**"}),
                         {"status": "ok", "remoteId": "922"})
        self.assertEqual(thread_types, [(2, "40", "50", True), (4, "40", "50", True)])

        # 6. Plain (noQuote=True) omits rootId/parentId/isReplyInThread for both POST and HTTP 400 fallback TEXT.
        self.raw.update(threadId="50", threadMessageType=0, parentId="45", rootId="42")
        plain_attempts = []

        def capture_plain(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": self.raw}}
            parsed = gateway.request_from_dict(req_cls, params)
            plain_attempts.append((parsed.type, params.get("rootId", ""), params.get("parentId", ""), params.get("isReplyInThread", False)))
            if parsed.type == TYPE_POST:
                err = RuntimeError("bad rich text")
                err.response = Mock(status_code=400)
                raise err
            return {"message": {"id": "923"}}

        self.client.api.side_effect = capture_plain
        self.assertEqual(channel.handle({"method": "reply", "chat": "66", "message": "50", "text": "**bold**", "noQuote": True}),
                         {"status": "ok", "remoteId": "923"})
        self.assertEqual(plain_attempts, [(2, "", "", False), (4, "", "", False)])

    def test_image_extraction_download_dedup_fallback_and_command_text(self):
        png_bytes = b"\x89PNG\r\n\x1a\n" + b"\x00" * 32
        jpg_bytes = b"\xff\xd8\xff\xe0" + b"\x00" * 32
        webp_bytes = b"RIFF\x24\x00\x00\x00WEBP" + b"\x00" * 24

        class RichDecoder:
            @staticmethod
            def message_dict(raw):
                return {
                    "msg_type": raw.get("msg_type", 2),
                    "from_type": 1,
                    "chat_type": raw.get("kind", 2),
                    "content": raw.get("body", ""),
                    "content_data": raw.get("content_data"),
                    "from_id": raw.get("fromId", "12"),
                }

            @staticmethod
            def extract_rich_text(rich_text):
                return rich_text.get("_text", "") if isinstance(rich_text, dict) else ""

            @staticmethod
            def is_thread_chat(info):
                return info.get("chatMode") == 2

        with tempfile.TemporaryDirectory() as media_dir:
            downloads = []
            blobs = {
                "img_cmd_1": png_bytes,
                "img_cmd_mid": jpg_bytes,
                "img_quote_1": jpg_bytes,
                "img_topic_1": webp_bytes,
                "img_bad_html": b"<html>login required</html>",
                "img_huge": b"\x89PNG\r\n\x1a\n" + b"\x00" * (5 * 1024 * 1024 + 10),
            }

            def fake_download(chat_id, msg_id, key, max_bytes, timeout):
                downloads.append((chat_id, msg_id, key))
                return blobs.get(key)

            channel = Channel(self.client, "12", RichDecoder, media_dir=media_dir, downloader=fake_download)

            # Plain text pretending to have leading [图片] without real image elements must NOT trigger.
            fake_raw = {
                "id": "60", "chatId": "66", "fromId": "12", "kind": 1, "msg_type": 4,
                "body": "[图片]\n/ai spoof", "createTime": channel.started,
            }
            self.assertIsNone(channel.origin(fake_raw, "66"))

            # Real image BEFORE /ai normalizes cleanly and marks hasImages=True.
            leading_raw = {
                "id": "61", "chatId": "66", "fromId": "12", "kind": 1, "msg_type": 2,
                "createTime": channel.started,
                "content_data": {
                    "richText": {
                        "_text": "[图片]\n/ai 看下图",
                        "elementIds": ["1"],
                        "elements": {"dictionary": {
                            "1": {"tag": 2, "property": {"image": {"imageKey": "img_cmd_1"}}},
                        }},
                    }
                },
            }
            leading_origin = channel.origin(leading_raw, "66")
            self.assertIsNotNone(leading_origin)
            self.assertEqual(leading_origin["text"], "/ai [图片]\n看下图")
            self.assertTrue(leading_origin["hasImages"])

            # /ai immediately followed by [图片] with no space separates command token.
            stuck_raw = {
                **leading_raw, "id": "62",
                "content_data": {
                    "richText": {
                        "_text": "/ai[图片]\n看红框",
                        "elementIds": ["1"],
                        "elements": {"dictionary": {
                            "1": {"tag": 2, "property": {"token": "img_cmd_1"}},
                        }},
                    }
                },
            }
            self.assertEqual(channel.origin(stuck_raw, "66")["text"], "/ai [图片]\n看红框")

            # Command with 2 images (2nd falls back from missing originKey -> middleKey + ignores invalid HTML),
            # quoted standalone image (msg_type=5) + duplicate of img_cmd_1, and thread root image.
            cmd_raw = {
                "id": "70", "chatId": "66", "fromId": "12", "kind": 2, "msg_type": 2,
                "threadId": "40", "threadMessageType": 2, "threadPosition": 3, "parentId": "65",
                "createTime": channel.started,
                "content_data": {
                    "richText": {
                        "_text": "/ai [图片] [图片] [图片] 看下",
                        "elementIds": ["1"],
                        "elements": {"dictionary": {
                            "1": {"tag": 22, "childIds": ["2", "3", "4"]},
                            "2": {"tag": 2, "property": {"image": {"imageKey": "img_cmd_1"}}},
                            "3": {"tag": 2, "property": {"originKey": "img_missing", "middleKey": "img_cmd_mid"}},
                            "4": {"tag": 2, "property": {"originKey": "img_bad_html", "middleKey": "img_huge"}},
                        }},
                    }
                },
            }
            quote_raw = {
                "id": "65", "chatId": "66", "fromId": "99", "kind": 2, "msg_type": 5,
                "body": "", "createTime": channel.started - 2,
                "content_data": {"imageV2": {"imageKey": "img_quote_1"}},
            }
            topic_raw = {
                "id": "40", "chatId": "66", "fromId": "88", "kind": 2, "msg_type": 2,
                "createTime": channel.started - 5,
                "content_data": {
                    "richText": {
                        "_text": "话题根描述 [图片] [图片]",
                        "elementIds": ["1", "2"],
                        "elements": {"dictionary": {
                            "1": {"tag": 2, "property": {"token": "img_cmd_1"}},
                            "2": {"tag": 2, "property": {"token": "img_topic_1"}},
                        }},
                    }
                },
            }
            store = {"70": cmd_raw, "65": quote_raw, "40": topic_raw}
            self.client.api.side_effect = lambda method, params: (
                {"messages": {mid: store[mid] for mid in params["messageIds"] if mid in store}}
                if method == "messages.PullMessagesByIdsRequest" else {"messages": {}}
            )

            # First turn in thread: includeThreadMedia=True pulls command + quoted + topic images.
            res = channel.handle({"method": "context", "chat": "66", "message": "70", "limit": 0, "includeThreadMedia": True})
            self.assertEqual(res["status"], "ok")
            names = [att["name"] for att in res["attachments"]]
            self.assertEqual(names, ["image-1.png", "image-2.jpg", "quoted-image-1.jpg", "topic-image-1.webp"])
            for att in res["attachments"]:
                self.assertTrue((Path(media_dir) / att["path"]).is_file())
            ctx_lines = json.loads(res["text"])
            self.assertEqual(ctx_lines[0]["source"], "引用")
            self.assertEqual(ctx_lines[0]["text"], "[图片]")
            self.assertEqual(ctx_lines[0]["attachments"], ["quoted-image-1.jpg"])
            self.assertEqual(ctx_lines[1]["source"], "话题根")
            # Duplicate img_cmd_1 reuses image-1.png without re-downloading.
            self.assertEqual(ctx_lines[1]["attachments"], ["image-1.png", "topic-image-1.webp"])
            self.assertEqual(downloads.count(("66", "40", "img_cmd_1")), 0)

            # Follow-up turn in thread: includeThreadMedia=False skips topic root images.
            downloads.clear()
            res2 = channel.handle({"method": "context", "chat": "66", "message": "70", "limit": 0, "includeThreadMedia": False})
            self.assertEqual([att["name"] for att in res2["attachments"]], ["image-1.png", "image-2.jpg", "quoted-image-1.jpg"])
            self.assertNotIn("attachments", json.loads(res2["text"])[1])

            # Enforces MAX_ATTACHMENTS cap.
            many_dict = {str(i + 1): {"tag": 2, "property": {"token": f"img_many_{i}"}} for i in range(MAX_ATTACHMENTS + 3)}
            for i in range(MAX_ATTACHMENTS + 3):
                blobs[f"img_many_{i}"] = png_bytes
            many_raw = {
                "id": "71", "chatId": "66", "fromId": "12", "kind": 1, "msg_type": 2,
                "createTime": channel.started,
                "content_data": {"richText": {"_text": "/ai 很多图", "elementIds": list(many_dict), "elements": {"dictionary": many_dict}}},
            }
            store["71"] = many_raw
            res_many = channel.handle({"method": "context", "chat": "66", "message": "71", "limit": 0})
            self.assertEqual(len(res_many["attachments"]), MAX_ATTACHMENTS)

    def test_download_feishu_image_redirect_cookie_scoping_and_limits(self):
        png_bytes = b"\x89PNG\r\n\x1a\n" + b"\x00" * 32
        calls = []

        class FakeResp:
            def __init__(self, status_code, body=b"", headers=None):
                self.status_code = status_code
                self._body = body
                self.headers = headers or {}

            def iter_content(self, size):
                for idx in range(0, len(self._body), size):
                    yield self._body[idx:idx + size]

            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

        responses = []

        def fake_get(url, **kwargs):
            calls.append((url, kwargs.get("cookies"), kwargs.get("allow_redirects")))
            return responses.pop(0)

        fake_requests = types.SimpleNamespace(get=fake_get)
        auth = types.SimpleNamespace(
            cookies={"session": "secret-cookie"},
            region=types.SimpleNamespace(file_host="https://internal-api-lark-file.feishu.cn", domain="feishu.cn"),
        )

        # Redirect to same domain keeps cookies; redirect to third-party CDN strips cookies.
        responses[:] = [
            FakeResp(302, headers={"Location": "https://file-cdn.feishu.cn/step2"}),
            FakeResp(302, headers={"Location": "https://cdn.example.net/signed?tok=1"}),
            FakeResp(200, body=png_bytes, headers={"Content-Length": str(len(png_bytes))}),
        ]
        result = download_feishu_image(auth, "66", "50", "img_v3_abc", requests_module=fake_requests)
        self.assertEqual(result, (png_bytes, ".png"))
        self.assertEqual(calls[0][1], {"session": "secret-cookie"})
        self.assertIs(calls[0][2], False)
        self.assertEqual(calls[1][1], {"session": "secret-cookie"})
        self.assertIsNone(calls[2][1])

        # Non-HTTPS redirect is rejected.
        responses[:] = [FakeResp(302, headers={"Location": "http://cdn.example.net/plain"})]
        self.assertIsNone(download_feishu_image(auth, "66", "50", "img_v3_abc", requests_module=fake_requests))

        # Oversize Content-Length and non-image body are rejected.
        responses[:] = [FakeResp(200, body=png_bytes, headers={"Content-Length": "99999999"})]
        self.assertIsNone(download_feishu_image(auth, "66", "50", "img_v3_abc", max_bytes=100, requests_module=fake_requests))
        responses[:] = [FakeResp(200, body=b"not an image at all")]
        self.assertIsNone(download_feishu_image(auth, "66", "50", "img_v3_abc", requests_module=fake_requests))
        self.assertEqual(detect_image_extension(b"GIF89a" + b"\x00" * 16), ".gif")

    def test_managed_sdk_extracts_post_and_standalone_protobuf_images(self):
        try:
            if importlib.util.find_spec("larkx.protocol") is None:
                from larkx.proto import compose, decoders, gateway
            else:
                from larkx.protocol.proto import decoders, gateway
                compose = None
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto", "larkx.protocol"):
                raise
            self.skipTest("run with a larkx SDK interpreter to exercise protobuf image extraction")

        L = gateway._lark_all()
        E = L.entities.RichTextElement
        png_bytes = b"\x89PNG\r\n\x1a\n" + b"\x00" * 32
        jpg_bytes = b"\xff\xd8\xff\xe0" + b"\x00" * 32

        post = L.entities.PostContent()
        rt = post.richText
        rt.elementIds.append("1")
        doc = rt.elements.dictionary["1"]
        doc.tag = E.DOCS
        doc.childIds.extend(["2", "3", "4"])

        p1 = rt.elements.dictionary["2"]
        p1.tag = E.P
        p1.childIds.append("5")
        el_img1 = rt.elements.dictionary["5"]
        el_img1.tag = E.IMG
        ip1 = E.ImageProperty(token="img_v3_tok_1")
        ip1.image.imageKey = "img_v3_key_1"
        el_img1.property = ip1.SerializeToString()

        p2 = rt.elements.dictionary["3"]
        p2.tag = E.P
        p2.childIds.append("6")
        el_txt = rt.elements.dictionary["6"]
        el_txt.tag = E.TEXT
        el_txt.property = E.TextProperty(content="/ai 看下两张图").SerializeToString()

        p3 = rt.elements.dictionary["4"]
        p3.tag = E.P
        p3.childIds.append("7")
        el_img2 = rt.elements.dictionary["7"]
        el_img2.tag = E.IMG
        el_img2.property = E.ImageProperty(originKey="img_v2_origin", middleKey="img_v2_mid").SerializeToString()

        ic = L.entities.ImageContent()
        ic.imageV2.imageKey = "img_v3_quoted"

        with tempfile.TemporaryDirectory() as media_dir:
            blobs = {"img_v3_key_1": png_bytes, "img_v2_origin": jpg_bytes, "img_v3_quoted": jpg_bytes}
            channel = Channel(self.client, "12", decoders, compose, gateway=gateway, media_dir=media_dir,
                              downloader=lambda chat_id, msg_id, key, max_bytes, timeout: blobs.get(key))
            raw_post = {
                "id": "80", "chatId": "66", "fromId": "12", "type": 2, "chatType": 2, "fromType": 1, "status": 1,
                "parentId": "79", "createTime": channel.started, "content": post.SerializeToString(),
            }
            raw_quote = {
                "id": "79", "chatId": "66", "fromId": "99", "type": 5, "chatType": 2, "fromType": 1, "status": 1,
                "createTime": channel.started - 1, "content": ic.SerializeToString(),
            }
            self.client.api.side_effect = lambda method, params: (
                {"messages": {k: {"80": raw_post, "79": raw_quote}[k] for k in params["messageIds"] if k in ("80", "79")}}
                if method == "messages.PullMessagesByIdsRequest" else {"messages": {}}
            )
            origin = channel.origin(raw_post, "66")
            self.assertIsNotNone(origin)
            self.assertEqual(origin["text"], "/ai [图片]\n看下两张图\n[图片]")
            self.assertTrue(origin["hasImages"])
            self.assertEqual(extract_message_images(decoders.message_dict(raw_post), E.ImageProperty), [
                ("img_v3_key_1", "img_v3_tok_1"),
                ("img_v2_origin", "img_v2_mid"),
            ])
            res = channel.handle({"method": "context", "chat": "66", "message": "80", "limit": 0})
            self.assertEqual(res["status"], "ok")
            self.assertEqual([att["name"] for att in res["attachments"]], ["image-1.png", "image-2.jpg", "quoted-image-1.jpg"])
            for att in res["attachments"]:
                self.assertTrue((Path(media_dir) / att["path"]).is_file())

    def test_outbound_send_chats_and_search(self):
        archive = Mock()
        channel = Channel(self.client, "12", Decoder, archive=archive)

        # 1. Plain send with default GitHub Markdown suffix
        default_sig = "[Lever](https://github.com/alfredxw/lever)"
        res = channel.handle({"method": "send", "chat": "66", "text": "进展已同步", "signature": default_sig})
        self.assertEqual(res, {"status": "ok", "remoteId": "1009", "chat": "66"})
        self.assertEqual(
            self.client.send_message.call_args.args[0],
            {"kind": "markdown", "text": "进展已同步\n\n—— [Lever](https://github.com/alfredxw/lever)"},
        )
        self.assertEqual(
            self.client.send_message.call_args.kwargs,
            {"root_id": None, "parent_id": None, "in_thread": False, "fallback": False},
        )
        archive.record_sent.assert_called_with("1009")

        # 2. Send to DM by user ID resolves chat via create_chat
        self.client.create_chat.return_value = "7701"
        res = channel.handle({"method": "send", "user": "88", "text": "私聊同步", "signature": ""})
        self.assertEqual(res, {"status": "ok", "remoteId": "1009", "chat": "7701"})
        self.client.create_chat.assert_called_once_with("88")
        self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "text", "text": "私聊同步"})
        self.assertEqual(self.client.send_message.call_args.args[1], "7701")

        # 3. Reply-to (quote vs thread) verifies target belongs to chat
        self.raw.update({"id": "50", "chatId": "66", "status": 1, "threadMessageType": 0})
        res = channel.handle({"method": "send", "chat": "66", "replyTo": "50", "text": "收到"})
        self.assertEqual(res["status"], "ok")
        self.assertEqual(
            self.client.send_message.call_args.kwargs,
            {"root_id": "50", "parent_id": "50", "in_thread": False, "fallback": False},
        )
        res = channel.handle({"method": "send", "chat": "66", "replyTo": "50", "inThread": True, "text": "话题回复"})
        self.assertEqual(res["status"], "ok")
        self.assertEqual(
            self.client.send_message.call_args.kwargs,
            {"root_id": "50", "parent_id": "50", "in_thread": True, "fallback": False},
        )
        # Reject replyTo in another chat
        res = channel.handle({"method": "send", "chat": "99", "replyTo": "50", "text": "错群"})
        self.assertEqual(res["status"], "failed")

        # 4. Reject invalid combinations
        self.assertEqual(channel.handle({"method": "send", "chat": "66", "user": "88", "text": "x"})["status"], "failed")
        self.assertEqual(channel.handle({"method": "send", "chat": "66", "inThread": True, "text": "x"})["status"], "failed")
        self.assertEqual(channel.handle({"method": "send", "chat": "66", "text": "   "})["status"], "failed")

        # 5. List recent chats resolves DM partner names in batch and normalizes ms timestamps
        self.client.feed_chats.return_value = ["66", "7701"]

        def chats_api(method, params):
            if method == "chats.PullChatsByIdsRequest":
                return {
                    "chats": {
                        "66": {"id": "66", "name": "  研发群 ", "type": 2, "chatMode": 1, "updateTime": 1700000000000},
                        "7701": {"id": "7701", "name": "", "type": 1, "chatterIds": ["12", "88"], "updateTime": 1700000500},
                    }
                }
            if method == "chatters.PullChattersByIdsRequest":
                return {"chatters": {"88": {"name": "Alice"}}}
            return {}

        self.client.api.side_effect = chats_api
        listed = channel.handle({"method": "chats", "limit": 10})
        self.assertEqual(listed, {
            "status": "ok",
            "chats": [
                {"chatId": "66", "chatType": "group", "name": "研发群", "updatedAt": 1700000000},
                {"chatId": "7701", "chatType": "dm", "name": "Alice", "updatedAt": 1700000500},
            ],
        })

        # 6. Search strips highlight tags and deduplicates
        self.client.search.return_value = [
            {"type": "user", "id": "88", "title": "<h>Alice</h> Chen", "summary": "Platform <h>Eng</h>"},
            {"type": "user", "id": "88", "title": "Alice Duplicate"},
            {"type": "group", "id": "66", "title": "<h>研发</h>群", "summary": ""},
            {"type": "bot", "id": "99", "title": "Ignored"},
        ]
        found = channel.handle({"method": "search", "query": "Alice", "limit": 10})
        self.assertEqual(found, {
            "status": "ok",
            "items": [
                {"type": "user", "id": "88", "name": "Alice Chen", "summary": "Platform Eng"},
                {"type": "group", "id": "66", "name": "研发群"},
            ],
        })
        self.assertEqual(channel.handle({"method": "search", "query": "  "})["status"], "failed")

    def test_managed_sdk_outbound_send_with_mentions_and_default_suffix(self):
        try:
            from larkx.proto import compose, decoders, gateway
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto"):
                raise
            self.skipTest("run with the plugin's managed interpreter to exercise the pinned SDK")

        channel = Channel(self.client, "12", decoders, compose)
        _, req_cls, _ = gateway.resolve_cmd("messages.PutMessageRequest")
        E = gateway._lark_all().entities.RichTextElement
        captured = []

        def gw(method, params):
            self.assertEqual(method, "messages.PutMessageRequest")
            captured.append(params)
            return {"message": {"id": "950"}}

        self.client.api.side_effect = gw
        res = channel.handle({
            "method": "send",
            "chat": "66",
            "text": "@Alice 请看一下 **发布单**",
            "signature": "[Lever](https://github.com/alfredxw/lever)",
            "mentions": [
                {"userId": "88", "name": "Alice"},
                {"userId": "89", "name": "Bob"},
            ],
        })
        self.assertEqual(res, {"status": "ok", "remoteId": "950", "chat": "66"})
        self.assertEqual(len(captured), 1)
        parsed = gateway.request_from_dict(req_cls, captured[0])
        self.assertEqual(list(parsed.atUserIdList), [88, 89])
        self.assertEqual(len(parsed.content.richText.atIds), 2)
        at_users = []
        links = []
        for el in parsed.content.richText.elements.dictionary.values():
            if el.tag == 5:
                ap = E.AtProperty()
                ap.ParseFromString(el.property)
                at_users.append((ap.userId, ap.content))
            elif el.tag == 6:
                lp = E.AnchorProperty()
                lp.ParseFromString(el.property)
                links.append((lp.content, lp.href))
        self.assertEqual(set(at_users), {("88", "@Alice"), ("89", "@Bob")})
        self.assertIn(("Lever", "https://github.com/alfredxw/lever"), links)

    def test_split_mentions_respects_boundaries_and_explicit_at_tags(self):
        mentions = [
            {"user_id": "88", "name": "周杨"},
            {"user_id": "89", "name": "周"},
            {"user_id": "91", "name": "Alice"},
        ]
        # Strict right word-char boundary: @周杨开了, @周明, @AliceChen, @Alice.com, and emails never match.
        self.assertEqual(
            _split_mentions("请@周杨 确认，不要切 @周杨开了 @周明 foo@Alice.test @AliceChen @Alice.com", mentions),
            [
                ("text", "请"),
                ("at", ("88", "周杨")),
                ("text", " 确认，不要切 @周杨开了 @周明 foo@Alice.test @AliceChen @Alice.com"),
            ],
        )
        # Punctuation and end-of-line are valid right boundaries.
        self.assertEqual(
            _split_mentions("@周，请看 @Alice", mentions),
            [("at", ("89", "周")), ("text", "，请看 "), ("at", ("91", "Alice"))],
        )
        # Explicit numeric <at> tags coexist with @name mentions; non-numeric / zero ids stay literal.
        self.assertEqual(
            _split_mentions(
                '<at id="101">@张三</at> 和 <at user_id="102">李四</at>、@周杨、<at id="103"></at> <at id="all">@所有人</at> <at id="0">零</at>',
                mentions,
                allow_explicit_tags=True,
                explicit_at_names={"103": "王五"},
            ),
            [
                ("at", ("101", "张三")),
                ("text", " 和 "),
                ("at", ("102", "李四")),
                ("text", "、"),
                ("at", ("88", "周杨")),
                ("text", "、"),
                ("at", ("103", "王五")),
                ("text", ' <at id="all">@所有人</at> <at id="0">零</at>'),
            ],
        )
        # _strip_explicit_at_tags degrades prose <at> tags while preserving inline and fenced code.
        self.assertEqual(
            _strip_explicit_at_tags(
                '<at id="101">@张三</at> 勿写 `<at id="101">@张三</at>`\n```\n<at id="101">@张三</at>\n```',
                {"101": "张三"},
            ),
            '@张三 勿写 `<at id="101">@张三</at>`\n```\n<at id="101">@张三</at>\n```',
        )

    def test_reply_auto_resolves_mentions_from_context_and_group_roster(self):
        class RichAtDecoder:
            @staticmethod
            def message_dict(raw):
                return {
                    "msg_type": raw.get("msg_type", 4),
                    "from_type": 1,
                    "chat_type": raw.get("kind", 2),
                    "content": raw.get("body", ""),
                    "content_data": raw.get("content_data"),
                    "from_id": raw["fromId"],
                }

            @staticmethod
            def extract_rich_text(rt):
                return rt.get("innerText", "")

            @staticmethod
            def is_thread_chat(info):
                return info.get("chatMode") == 2

        quoted = {"id": "45", "chatId": "66", "fromId": "88", "kind": 2, "body": "帮开下权限", "createTime": self.channel.started - 5}
        earlier = {
            "id": "49",
            "chatId": "66",
            "fromId": "77",
            "kind": 2,
            "msg_type": 2,
            "body": "@李四 关注下",
            "createTime": self.channel.started - 2,
            "content_data": {
                "richText": {
                    "innerText": "@李四 关注下",
                    "elements": {"dictionary": {"1": {"tag": 5, "property": {"userId": "89", "content": "@李四"}}}},
                }
            },
        }
        trigger = {**self.raw, "id": "50", "parentId": "45", "position": 17, "body": "/ai 开一下"}
        api_calls = []

        def api(method, params):
            api_calls.append((method, params))
            if method == "messages.PullMessagesByIdsRequest":
                data = {"50": trigger, "45": quoted}
                return {"messages": {k: data[k] for k in params["messageIds"] if k in data}}
            if method == "messages.PullMessagesByPositionsRequest":
                return {"messages": {"16": earlier}}
            if method == "chats.PullChatChattersRequest":
                return {
                    "chatters": {
                        "12": {"name": "王兴广"},
                        "88": {"name": "周杨", "alias": "私密备注"},
                        "90": {"name": "陈明"},
                        "95": {"name": "研发助手", "type": 2},
                    },
                    "groupNicknames": {90: "小明哥"},
                }
            if method == "chatters.PullChattersByIdsRequest":
                data = {"77": {"name": "路人"}}
                return {"chatters": {u: data[u] for u in params["chatterIds"] if u in data}}
            raise AssertionError(f"unexpected RPC {method}: {params}")

        self.client.api.side_effect = api
        channel = Channel(self.client, "12", RichAtDecoder, compose=object())
        sent = []
        channel._send_managed_markdown = lambda *args, **kwargs: (sent.append(("md", kwargs.get("mentions"))), "960")[1]
        channel._send_managed_text = lambda *args, **kwargs: (sent.append(("text", kwargs.get("mentions"))), "961")[1]

        # context() enriches senderName and appends the group member/bot summary while warming caches.
        ctx = channel.handle({"method": "context", "chat": "66", "message": "50", "limit": 1})
        self.assertEqual(ctx["status"], "ok")
        parsed_ctx = json.loads(ctx["text"])
        self.assertEqual(parsed_ctx[0]["senderName"], "周杨")
        self.assertEqual(parsed_ctx[1]["senderName"], "路人")
        self.assertEqual(parsed_ctx[-1]["source"], "群成员")
        self.assertIn("研发助手[BOT](id=95)", parsed_ctx[-1]["members"])
        self.assertIn("周杨(id=88)", parsed_ctx[-1]["members"])
        self.assertIn("小明哥(id=90)", parsed_ctx[-1]["members"])

        # Reply resolves @周杨, @小明哥 (groupNickname), @研发助手 (bot), and @李四 (RT_AT label);
        # private alias @私密备注 is NOT matched; warm caches require zero chatter/roster/search RPCs.
        api_calls.clear()
        res = channel.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": "@周杨 开了，@小明哥 @研发助手 @李四 知悉，@私密备注 忽略。",
            "signature": "[Lever](https://github.com/alfredxw/lever)",
        })
        self.assertEqual(res, {"status": "ok", "remoteId": "960"})
        self.assertEqual(len(sent), 1)
        self.assertEqual(sent[0][0], "md")
        self.assertEqual(
            {m["user_id"]: m["name"] for m in sent[0][1]},
            {"88": "周杨", "90": "小明哥", "95": "研发助手", "89": "李四"},
        )
        methods = [m for m, _ in api_calls]
        self.assertNotIn("chats.PullChatChattersRequest", methods)
        self.client.search.assert_not_called()

        # Second reply hits cached chatter names (including negative cache for uid 89) with zero extra lookups.
        api_calls.clear()
        sent.clear()
        res2 = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": "@周杨 刷新看看"})
        self.assertEqual(res2, {"status": "ok", "remoteId": "961"})
        self.assertEqual(sent, [("text", [{"user_id": "88", "name": "周杨"}])])
        self.assertEqual(api_calls, [("messages.PullMessagesByIdsRequest", {"messageIds": ["50"]})])

    def test_reply_direct_explicit_at_tags_for_non_members_and_lark_twin_fallback(self):
        trigger = {**self.raw, "id": "50", "body": "/ai 通知外部同学"}
        api_calls = []

        def api(method, params):
            api_calls.append(method)
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": trigger}}
            if method == "chatters.PullChattersByIdsRequest":
                return {"chatters": {"998": {"name": "空标签同学"}}}
            raise AssertionError(f"unexpected RPC {method}: {params}")

        self.client.api.side_effect = api
        channel = Channel(self.client, "12", Decoder, compose=object())
        sent = []
        channel._send_managed_text = lambda *args, **kwargs: (
            sent.append((kwargs.get("mentions"), kwargs.get("allow_explicit_tags"), kwargs.get("explicit_at_names"))),
            "970",
        )[1]

        # Direct <at id="999">@外部同学</at> works for a non-member with 0 roster/chatter lookups.
        res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": '<at id="999">@外部同学</at> 请关注'})
        self.assertEqual(res, {"status": "ok", "remoteId": "970"})
        self.assertEqual(sent, [([], True, {})])
        self.assertEqual(api_calls, ["messages.PullMessagesByIdsRequest"])

        # Empty <at id="998"></at> resolves public name via PullChattersByIdsRequest without pulling group roster.
        api_calls.clear()
        sent.clear()
        res2 = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": '<at id="998"></at> 请看'})
        self.assertEqual(res2, {"status": "ok", "remoteId": "970"})
        self.assertEqual(sent, [([], True, {"998": "空标签同学"})])
        self.assertEqual(api_calls, ["messages.PullMessagesByIdsRequest", "chatters.PullChattersByIdsRequest"])

        # External lark-twin (compose=None) strips <at> tags cleanly to @display instead of leaking raw tags.
        twin_channel = Channel(self.client, "12", Decoder, compose=None)
        res3 = twin_channel.handle({"method": "reply", "chat": "66", "message": "50", "text": '<at id="999">@外部同学</at> 好了'})
        self.assertEqual(res3["status"], "ok")
        self.assertEqual(self.client.send_message.call_args.args[0], {"kind": "text", "text": "@外部同学 好了"})

    def test_reply_auto_mentions_safety_guards_ambiguity_and_dm(self):
        trigger = {**self.raw, "id": "50", "body": "/ai hi"}

        # 1. Code blocks, inline code, emails, URLs, @所有人/@all, invalid <at id="all">, and signature-only @ make 0 chatter RPCs.
        api_methods = []

        def api_only_origin(method, params):
            api_methods.append(method)
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": trigger}}
            raise AssertionError(f"should not call {method} for non-mention text")

        self.client.api.side_effect = api_only_origin
        channel = Channel(self.client, "12", Decoder, compose=object())
        sent = []
        channel._send_managed_markdown = lambda *args, **kwargs: (
            sent.append((kwargs.get("mentions"), kwargs.get("allow_explicit_tags"))),
            "980",
        )[1]
        channel._send_managed_text = lambda *args, **kwargs: (
            sent.append((kwargs.get("mentions"), kwargs.get("allow_explicit_tags"))),
            "981",
        )[1]

        safe_cases = [
            ("普通回复无艾特", "—— @周杨"),
            ("请勿写 `@周杨` 或 `<at id=\"88\">@周杨</at>`", ""),
            ("```python\n@周杨\n<at id=\"88\">@周杨</at>\n```\n看 https://example.com/@周杨 和 [@周杨](https://example.com)", ""),
        ]
        for body, sig in safe_cases:
            api_methods.clear()
            sent.clear()
            res = channel.handle({"method": "reply", "chat": "66", "message": "50", "text": body, "signature": sig})
            self.assertEqual(res["status"], "ok")
            self.assertEqual(sent, [([], False)], f"expected no mentions for {body!r}")
            self.assertEqual(api_methods, ["messages.PullMessagesByIdsRequest"])

        # 2. Ambiguous duplicate names and shorter-name overlap with ambiguous longer name are strictly skipped.
        def api_ambiguous(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"50": trigger}}
            if method == "chatters.PullChattersByIdsRequest":
                return {"chatters": {"12": {"name": "王兴广"}}}
            if method == "chats.PullChatChattersRequest":
                return {
                    "chatters": {
                        "12": {"name": "王兴广"},
                        "88": {"name": "周杨"},
                        "99": {"name": "周杨"},
                        "71": {"name": "Alice"},
                        "101": {"name": "Bot Pro", "type": 2},
                        "102": {"name": "Bot Pro", "type": 2},
                        "103": {"name": "Bot", "type": 2},
                    }
                }
            raise AssertionError(f"unexpected {method}")

        self.client.api.side_effect = api_ambiguous
        ch_amb = Channel(self.client, "12", Decoder, compose=object())
        sent_amb = []
        ch_amb._send_managed_text = lambda *args, **kwargs: (
            sent_amb.append((kwargs.get("mentions"), kwargs.get("allow_explicit_tags"))),
            "982",
        )[1]

        # Duplicate @周杨, glued @周杨开了, @AliceChen, wrong-case @alice, @所有人/@all, <at id="all">,
        # and @Bot overlapping ambiguous @Bot Pro are ALL rejected; only exact @Alice matches.
        res = ch_amb.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": '@周杨 @周杨开了 @AliceChen @alice @Bot 和 @Bot Pro @所有人 @all <at id="all">所有人</at> @Alice 请看',
        })
        self.assertEqual(res["status"], "ok")
        self.assertEqual(sent_amb, [([{"user_id": "71", "name": "Alice"}], False)])

        # Duplicate @周杨 can still be disambiguated explicitly via <at id="88">@周杨</at>.
        sent_amb.clear()
        res_explicit = ch_amb.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": '<at id="88">@周杨</at> 开了',
        })
        self.assertEqual(res_explicit["status"], "ok")
        self.assertEqual(sent_amb, [([], True)])

        # 3. DM resolves partner from get_chat_info without calling group roster or search.
        dm_trigger = {**self.raw, "id": "51", "chatId": "7701", "kind": 1, "body": "/ai hi"}
        self.client.get_chat_info.return_value = {"chatMode": 1, "type": 1, "p2pChatterId": "88"}
        self.client.search.reset_mock()

        def api_dm(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                return {"messages": {"51": dm_trigger}}
            if method == "chatters.PullChattersByIdsRequest":
                return {"chatters": {"12": {"name": "王兴广"}, "88": {"name": "周杨"}}}
            raise AssertionError(f"DM must not call {method}")

        self.client.api.side_effect = api_dm
        ch_dm = Channel(self.client, "12", Decoder, compose=object())
        sent_dm = []
        ch_dm._send_managed_text = lambda *args, **kwargs: (sent_dm.append(kwargs.get("mentions")), "983")[1]
        res_dm = ch_dm.handle({"method": "reply", "chat": "7701", "message": "51", "text": "@周杨 好了"})
        self.assertEqual(res_dm, {"status": "ok", "remoteId": "983"})
        self.assertEqual(sent_dm, [[{"user_id": "88", "name": "周杨"}]])
        self.client.search.assert_not_called()

    def test_managed_sdk_reply_auto_mentions_markdown_plain_and_fallback(self):
        try:
            from larkx.proto import compose, decoders, gateway, proto_pb2
        except ModuleNotFoundError as error:
            if error.name not in ("larkx", "larkx.proto"):
                raise
            self.skipTest("run with the plugin's managed interpreter to exercise the pinned SDK")

        _, req_cls, _ = gateway.resolve_cmd("messages.PutMessageRequest")
        E = gateway._lark_all().entities.RichTextElement

        # Build real serialized protobuf content for trigger (/ai @周杨 帮开一下) and quoted message from Alice (89).
        trigger_msg_req = compose.message_request(
            "66",
            text="/ai @周杨 帮开一下",
            mentions=[{"user_id": "88", "name": "周杨"}],
        )
        trigger_post = proto_pb2.PostContent()
        trigger_post.richText.ParseFromString(trigger_msg_req.content.richText.SerializeToString())

        quoted_msg_req = compose.message_request("66", text="please grant access")
        quoted_text = proto_pb2.TextContent()
        quoted_text.richText.ParseFromString(quoted_msg_req.content.richText.SerializeToString())

        trigger_raw = {
            "id": "50",
            "chatId": "66",
            "fromId": "12",
            "chatType": 2,
            "type": TYPE_POST,
            "status": 1,
            "createTime": self.channel.started,
            "parentId": "45",
            "position": 17,
            "content": trigger_post.SerializeToString(),
        }
        quoted_raw = {
            "id": "45",
            "chatId": "66",
            "fromId": "89",
            "chatType": 2,
            "type": TYPE_TEXT,
            "status": 1,
            "createTime": self.channel.started - 5,
            "content": quoted_text.SerializeToString(),
        }

        channel = Channel(self.client, "12", decoders, compose, gateway=gateway)
        captured = []
        fail_next_at = [False]

        def gw(method, params):
            if method == "messages.PullMessagesByIdsRequest":
                data = {"50": trigger_raw, "45": quoted_raw}
                return {"messages": {k: data[k] for k in params["messageIds"] if k in data}}
            if method == "chats.PullChatChattersRequest":
                return {"chatters": {"12": {"name": "王兴广"}, "89": {"name": "Alice"}}}
            if method == "chatters.PullChattersByIdsRequest":
                # Deliberately omit 88 to verify protobuf AtProperty label from trigger_raw resolves 88 directly!
                return {"chatters": {"89": {"name": "Alice"}}}
            if method == "messages.PutMessageRequest":
                parsed = gateway.request_from_dict(req_cls, params)
                captured.append(parsed)
                if fail_next_at[0] and list(parsed.atUserIdList):
                    err = RuntimeError("bad mention")
                    err.response = Mock(status_code=400)
                    raise err
                return {"message": {"id": f"99{len(captured)}"}}
            raise AssertionError(f"unexpected {method}: {params}")

        self.client.api.side_effect = gw
        self.client.get_chat_info.return_value = {"chatMode": 1, "name": "Eagleye研发"}

        # 1. Markdown post with default Lever link signature: prose @周杨 and direct <at id="999">@外部同学</at>
        # both become real RT_AT nodes, while inline code `@周杨` and `<at id="999">@外部同学</at>` stay literal.
        res = channel.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": '@周杨 开了，同步 <at id="999">@外部同学</at>；不要写 `@周杨` 或 `<at id="999">@外部同学</at>`。',
            "signature": "[Lever](https://github.com/alfredxw/lever)",
        })
        self.assertEqual(res["status"], "ok")
        self.assertEqual(len(captured), 1)
        p1 = captured[0]
        self.assertEqual(p1.type, TYPE_POST)
        self.assertEqual(list(p1.atUserIdList), [88, 999])
        self.assertEqual(len(p1.content.richText.atIds), 2)
        at_nodes = []
        text_nodes = []
        links = []
        for el in p1.content.richText.elements.dictionary.values():
            if el.tag == 5:
                ap = E.AtProperty()
                ap.ParseFromString(el.property)
                at_nodes.append((ap.userId, ap.content))
            elif el.tag == 1:
                tp = E.TextProperty()
                tp.ParseFromString(el.property)
                text_nodes.append(tp.content)
            elif el.tag == 6:
                lp = E.AnchorProperty()
                lp.ParseFromString(el.property)
                links.append((lp.content, lp.href))
        self.assertEqual(set(at_nodes), {("88", "@周杨"), ("999", "@外部同学")})
        self.assertIn("@周杨", text_nodes)
        self.assertIn('<at id="999">@外部同学</at>', text_nodes)
        self.assertIn(("Lever", "https://github.com/alfredxw/lever"), links)

        # 2. Plain text reply (no markdown, no signature -> TYPE_TEXT) resolves @Alice and direct <at id="999">@外部同学</at> while ignoring email.
        captured.clear()
        res2 = channel.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": '发给 foo@Alice.test 并抄送 @Alice 和 <at id="999">@外部同学</at> 确认',
            "signature": "",
        })
        self.assertEqual(res2["status"], "ok")
        self.assertEqual(len(captured), 1)
        p2 = captured[0]
        self.assertEqual(p2.type, TYPE_TEXT)
        self.assertEqual(list(p2.atUserIdList), [89, 999])
        self.assertEqual(len(p2.content.richText.atIds), 2)
        p2_ats = []
        p2_texts = []
        for el in p2.content.richText.elements.dictionary.values():
            if el.tag == 5:
                ap = E.AtProperty()
                ap.ParseFromString(el.property)
                p2_ats.append((ap.userId, ap.content))
            elif el.tag == 1:
                tp = E.TextProperty()
                tp.ParseFromString(el.property)
                p2_texts.append(tp.content)
        self.assertEqual(set(p2_ats), {("89", "@Alice"), ("999", "@外部同学")})
        self.assertIn("发给 foo@Alice.test 并抄送 ", p2_texts)

        # 3. 4xx when sending mentions safely degrades to plain text without raw <at> tags so delivery still succeeds.
        captured.clear()
        fail_next_at[0] = True
        res3 = channel.handle({
            "method": "reply",
            "chat": "66",
            "message": "50",
            "text": '<at id="999">@外部同学</at> 开了',
            "signature": "",
        })
        self.assertEqual(res3["status"], "ok")
        self.assertEqual(len(captured), 2)
        self.assertEqual(list(captured[0].atUserIdList), [999])
        self.assertEqual(list(captured[1].atUserIdList), [])
        self.assertEqual(captured[1].content.richText.innerText, "@外部同学 开了")
