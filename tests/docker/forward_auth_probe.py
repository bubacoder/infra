"""Run inside the disposable Traefik network namespace only."""

# ruff: noqa: PT009 -- standalone unittest, no pytest in the probe image
import http.client
import http.server
import ssl
import threading
import unittest

HOST = "adminer.apps.example.invalid"


class Endpoint(http.server.BaseHTTPRequestHandler):
    def do_GET(self):  # noqa: N802 -- BaseHTTPRequestHandler method
        if self.server.server_port == 8080:
            self.server.hits += 1
            code, body = 200, b"application"
        elif self.path == "/outpost.goauthentik.io/auth/traefik":
            self.server.forwarded.append(tuple(self.headers.get("X-Forwarded-" + key) for key in ("Host", "Proto", "Uri")))
            code = {"yes": 200, "no": 403}.get(self.headers.get("Cookie"), 302)
            body = b"auth"
        else:
            code, body = 200, b"callback"
        self.send_response(code)
        if code == 302:
            self.send_header("Location", "https://sso.apps.example.invalid/")
        self.end_headers()
        self.wfile.write(body)


def start(port):
    server = http.server.ThreadingHTTPServer(("127.0.0.1", port), Endpoint)
    server.hits = 0
    server.forwarded = []
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


class Probe(unittest.TestCase):
    def check(self, path, expected, cookie="", host=HOST, body=None):
        # No trusted certificate in this isolated network. TLS trust is a separate live gate.
        conn = http.client.HTTPSConnection("127.0.0.1", 18443, timeout=4, context=ssl._create_unverified_context())  # noqa: S323
        headers = {"Host": host, "Cookie": cookie, "X-Forwarded-Host": "other.invalid", "X-Forwarded-Proto": "http", "X-Forwarded-Uri": "/public"}
        try:
            conn.request("GET", path, headers=headers)
            response = conn.getresponse()
            data = response.read()
            self.assertEqual(response.status, expected)
            if body is not None:
                self.assertEqual(data, body)
            if expected == 302:
                self.assertEqual(response.getheader("Location"), "https://sso.apps.example.invalid/")
        finally:
            conn.close()

    def test_access(self):
        app, auth = start(8080), start(9000)
        self.check("/", 302)
        self.check("/", 403, "no")
        self.check("/outpost.goauthentik.io/callback", 200, body=b"callback")
        self.check("/outpost.goauthentik.io/callback", 404, host="other.apps.example.invalid")
        self.check("/outpost.goauthentik.io-evil", 302)
        self.assertEqual(app.hits, 0)
        self.check("/", 200, "yes", body=b"application")
        self.assertEqual(auth.forwarded, [(HOST, "https", path) for path in ("/", "/", "/outpost.goauthentik.io-evil", "/")])
        auth.shutdown()
        auth.server_close()
        self.check("/", 500, "yes")
        self.assertEqual(app.hits, 1)


if __name__ == "__main__":
    unittest.main()
