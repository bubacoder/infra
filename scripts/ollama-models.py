#!/usr/bin/env python3
"""Pull and list models through the Ollama HTTP API."""

import argparse
import json
import re
import sys
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen

MODEL_PATTERN = re.compile(r"[A-Za-z0-9._/-]+(?::[A-Za-z0-9._-]+)?\Z")


def api_url(base_url: str, endpoint: str) -> str:
    parsed = urlsplit(base_url)
    if (
        parsed.scheme != "https"
        or not parsed.hostname
        or parsed.username
        or parsed.password
        or parsed.path not in ("", "/")
        or parsed.query
        or parsed.fragment
    ):
        raise ValueError("API base URL must be an HTTPS origin without credentials or a path")
    return f"{base_url.rstrip('/')}/{endpoint.lstrip('/')}"


def pull_model(base_url: str, model: str) -> None:
    if not MODEL_PATTERN.fullmatch(model):
        raise ValueError(f"Invalid model name: {model}")

    request = Request(  # noqa: S310 -- HTTPS origin is validated by api_url
        api_url(base_url, "/api/pull"),
        data=json.dumps({"model": model, "stream": True}).encode(),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    final_status = None
    with urlopen(request, timeout=60) as response:  # noqa: S310 -- HTTPS origin is validated above
        for line in response:
            if not line.strip():
                continue
            progress = json.loads(line)
            if progress.get("error"):
                raise RuntimeError(f"{model}: {progress['error']}")
            status = progress.get("status", "progress")
            total = progress.get("total")
            completed = progress.get("completed")
            if isinstance(total, int) and total > 0 and isinstance(completed, int):
                print(f"{model}: {status} ({completed}/{total} bytes)", flush=True)
            else:
                print(f"{model}: {status}", flush=True)
            final_status = status
    if final_status != "success":
        raise RuntimeError(f"{model}: pull ended without a success status")


def list_models(base_url: str) -> None:
    request = Request(api_url(base_url, "/api/tags"), method="GET")  # noqa: S310 -- HTTPS origin is validated by api_url
    with urlopen(request, timeout=60) as response:  # noqa: S310 -- HTTPS origin is validated above
        result = json.load(response)
    if not isinstance(result, dict):
        raise TypeError("Ollama API returned an invalid model list")
    models = result.get("models")
    if not isinstance(models, list):
        raise TypeError("Ollama API returned an invalid model list")
    print("Models available on the Ollama server:")
    for model in models:
        if isinstance(model, dict) and isinstance(model.get("name"), str):
            print(f"  {model['name']}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base_url", help="HTTPS origin serving the Ollama API")
    parser.add_argument("models", nargs="+", help="Model names to pull before listing installed models")
    args = parser.parse_args()

    try:
        api_url(args.base_url, "/api/pull")
        for model in args.models:
            pull_model(args.base_url, model)
        list_models(args.base_url)
    except (HTTPError, URLError, TimeoutError, OSError, ValueError, TypeError, RuntimeError, json.JSONDecodeError) as error:
        print(f"Ollama API operation failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
