"""Prepare private in-memory inputs for the existing-host Traefik adapter."""

import json
import re
import sys
from pathlib import Path

from scripts.bootstrap import config, traefik

ROOT = Path(__file__).resolve().parents[2]


def prepare(request):
    """Validate metadata and securely resolve the controller-owned token."""
    allowed = {"name", "email", "settings", "token_file"}
    if not isinstance(request, dict) or set(request) != allowed:
        raise ValueError("Invalid existing-host Traefik request.")
    name = request["name"]
    if not isinstance(name, str) or not re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", name):
        raise ValueError("Existing-host deployment name must be a DNS label.")
    if not isinstance(request["token_file"], str) or not Path(request["token_file"]).is_absolute():
        raise ValueError("Cloudflare token file must be an absolute path.")
    value = {
        "roles": ["k3s", "k3s_traefik"],
        "vm": {"name": name},
        "host": {"acme_email": request["email"]},
        "k3s": {"traefik": request["settings"]},
    }
    traefik.validate_profile(value, ROOT)
    if not set(request["settings"]) >= traefik.PORT_FIELDS:
        raise ValueError("Existing-host ingress requires explicit HTTP and HTTPS ports.")
    token = config.read_secret_file(request["token_file"], ROOT)
    if not re.fullmatch(r"[A-Za-z0-9_-]+", token) or token.startswith("REPLACE"):
        raise ValueError("Cloudflare token file contains an invalid token.")
    return {"manifests": traefik.manifests(value, ROOT), "token": token}


def main():
    try:
        result = prepare(json.load(sys.stdin))
    except (ValueError, KeyError, TypeError, OSError, UnicodeError, config.ConfigError, traefik.TraefikError):
        print("Existing-host Traefik inputs or private credential file are invalid.", file=sys.stderr)
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    sys.exit(main())
