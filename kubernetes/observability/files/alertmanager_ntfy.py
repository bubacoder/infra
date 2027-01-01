"""Translate Alertmanager webhooks into readable ntfy notifications."""

from __future__ import annotations

import json
import logging
import os
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

LOGGER = logging.getLogger(__name__)
NTFY_URL_FILE = Path(os.environ.get("NTFY_URL_FILE", "/run/secrets/ntfy-webhook-url"))
CLUSTER = os.environ.get("CLUSTER_NAME", "homelab")


class AlertmanagerNtfyHandler(BaseHTTPRequestHandler):
    """Accept Alertmanager webhooks and publish their summaries to ntfy."""

    def do_POST(self) -> None:  # noqa: N802
        try:
            content_length = int(self.headers["Content-Length"])
            payload = json.loads(self.rfile.read(content_length))
            alerts = payload["alerts"]
            message = "\n".join(alert["annotations"]["summary"] for alert in alerts)
            status = payload["status"]
            request = Request(  # noqa: S310 - operator-managed ntfy URL
                NTFY_URL_FILE.read_text().strip(),
                data=message.encode(),
                headers={
                    "Title": f"{CLUSTER} {status}",
                    "Priority": "5" if status == "firing" else "3",
                    "Tags": "rotating_light" if status == "firing" else "white_check_mark",
                },
                method="POST",
            )
            with urlopen(request, timeout=10):  # noqa: S310
                pass
        except (KeyError, TypeError, ValueError, OSError, HTTPError, URLError) as error:
            LOGGER.warning("Could not relay Alertmanager notification: %s", error)
            self.send_error(502)
            return

        self.send_response(200)
        self.end_headers()


def main() -> None:
    """Run the internal webhook receiver."""
    logging.basicConfig(level=logging.INFO)
    HTTPServer(("", 8080), AlertmanagerNtfyHandler).serve_forever()


if __name__ == "__main__":
    main()
