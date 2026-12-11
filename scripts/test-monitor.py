#!/usr/bin/env python3
# SPDX-License-Identifier: GPL-2.0-or-later
"""Tests of scripts/monitor.py's rules that need no Docker: the TDLib
login check against a stand-in for the daemon's GET /v1/status on
loopback, and the alert it leads to. Nothing is sent and no settings
file is read.

Usage: scripts/test-monitor.py [-v]
"""

import base64
import hashlib
import http.server
import importlib.util
import json
import os
import sys
import tempfile
import threading
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.dont_write_bytecode = True  # no __pycache__ in the checkout
spec = importlib.util.spec_from_file_location(
    "monitor", os.path.join(HERE, "monitor.py"))
monitor = importlib.util.module_from_spec(spec)
spec.loader.exec_module(monitor)

APP_KEY = base64.b64encode(bytes(range(32))).decode()
BEARER = hashlib.blake2b(b"tgloggerd:internal-api:v1",
                         key=bytes(range(32)), digest_size=32).hexdigest()


class FakeDaemon(http.server.BaseHTTPRequestHandler):
    status = {"tdlib": "ready", "since": 1763400000}

    def do_GET(self):
        if self.headers.get("Authorization") != "Bearer " + BEARER:
            self.send_response(401)
            self.end_headers()
            return
        body = json.dumps(self.status).encode()
        self.send_response(200 if self.path == "/v1/status" else 404)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


def settings(**extra):
    raw = {"TGL_MONITOR_STATE_DIR": tempfile.mkdtemp(),
           "DOCKER_HOST": "unix:///nonexistent"}
    raw.update(extra)
    return monitor.Settings(raw)


def daemon_info(env, ip="127.0.0.1"):
    return {"Config": {"Env": env},
            "NetworkSettings": {"Networks": {"tgloggerd_tgnet":
                                             {"IPAddress": ip}}}}


class TdlibCheck(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0),
                                                  FakeDaemon)
        cls.port = cls.srv.server_address[1]
        cls.thread = threading.Thread(target=cls.srv.serve_forever,
                                      daemon=True)
        cls.thread.start()

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()
        cls.srv.server_close()

    def run_check(self, env, status=None):
        FakeDaemon.status = status or {"tdlib": "ready", "since": 1}
        run = monitor.Run(settings(), {}, False)
        run.by_service["tgloggerd"] = daemon_info(env)
        run.guarded("tdlib", run.check_tdlib)
        return run.result["tdlib"]

    def env(self, key=APP_KEY, listen=None):
        return ["PATH=/usr/bin", f"WEB_APP_KEY={key}",
                f"TG_API_LISTEN={listen or f'0.0.0.0:{self.port}'}"]

    def test_ready_passes(self):
        self.assertEqual(self.run_check(self.env()), "")

    def test_waiting_fails(self):
        r = self.run_check(self.env(), {"tdlib": "waiting",
                                        "since": int(time.time())})
        self.assertIn("waiting", r)
        self.assertIn("docs/tdlib-login.md", r)

    def test_closing_fails(self):
        r = self.run_check(self.env(), {"tdlib": "closing", "since": 0})
        self.assertIn("closing", r)

    def test_url_safe_unpadded_key(self):
        k = base64.urlsafe_b64encode(bytes(range(32))).decode().rstrip("=")
        self.assertEqual(self.run_check(self.env(key=k)), "")

    def test_wrong_key_fails_without_showing_it(self):
        other = base64.b64encode(b"x" * 32).decode()
        r = self.run_check(self.env(key=other))
        self.assertIn("401", r)
        self.assertNotIn(other, r)
        self.assertNotIn(BEARER, r)

    def test_short_key_fails_without_showing_it(self):
        k = base64.b64encode(b"short").decode()
        r = self.run_check(self.env(key=k))
        self.assertIn("WEB_APP_KEY", r)
        self.assertNotIn(k, r)

    def test_api_off_fails(self):
        r = self.run_check(["WEB_APP_KEY=" + APP_KEY, "TG_API_LISTEN="])
        self.assertIn("TG_API_LISTEN", r)

    def test_no_answer_fails(self):
        s = __import__("socket").socket()
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
        s.close()  # nothing listens there now
        r = self.run_check(self.env(listen=f"0.0.0.0:{port}"))
        self.assertIn("no answer", r)

    def test_no_container_fails(self):
        run = monitor.Run(settings(), {}, False)
        run.guarded("tdlib", run.check_tdlib)
        self.assertTrue(run.result["tdlib"])

    def test_alert_after_two_runs(self):
        state = {}
        for i, want in ((0, False), (1, True)):
            msg = monitor.decide({"tdlib": "TDLib client waiting"}, state,
                                 1000.0 + i * 300, 6, 25, "h")
            self.assertEqual("tdlib: TDLib client waiting" in msg, want)


if __name__ == "__main__":
    unittest.main()
