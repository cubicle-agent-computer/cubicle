"""Review T7: a receipt's verdict and text must come from one snapshot of the audit log."""
import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from cubicle import Client


def receipt(verdict):
    return {"Verdict": verdict, "Reasons": []}


class Server:
    """Answers each /receipt request with the next response, so the log 'changes' between
    requests: a client that asks twice gets a VERIFIED object and FLAGGED text."""

    def __init__(self, responses):
        self.responses, self.queries = list(responses), []
        outer = self

        class H(BaseHTTPRequestHandler):
            def do_GET(self):
                outer.queries.append(self.path)
                body = outer.responses.pop(0)
                b = body.encode() if isinstance(body, str) else json.dumps(body).encode()
                self.send_response(200)
                self.send_header("Content-Length", str(len(b)))
                self.end_headers()
                self.wfile.write(b)

            def log_message(self, *a):
                pass

        self.httpd = HTTPServer(("127.0.0.1", 0), H)
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.url = "http://127.0.0.1:%d" % self.httpd.server_port

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


class ReceiptTest(unittest.TestCase):
    def sandbox(self, srv):
        return Client(srv.url, api_key="k").sandbox("sbx-1")

    def test_one_request(self):
        srv = Server([{"receipt": receipt("VERIFIED"), "text": "VERDICT: ✓ VERIFIED"}, "VERDICT: ⚑ FLAGGED"])
        self.addCleanup(srv.close)
        r = self.sandbox(srv).receipt()
        self.assertEqual((r.verdict, r.text), ("VERIFIED", "VERDICT: ✓ VERIFIED"))
        self.assertEqual(len(srv.queries), 1)
        self.assertIn("format=bundle", srv.queries[0])

    def test_older_api(self):
        srv = Server([receipt("FLAGGED"), "VERDICT: ⚑ FLAGGED"])
        self.addCleanup(srv.close)
        r = self.sandbox(srv).receipt()
        self.assertEqual((r.verdict, r.text, len(srv.queries)), ("FLAGGED", "VERDICT: ⚑ FLAGGED", 2))


if __name__ == "__main__":
    unittest.main()
