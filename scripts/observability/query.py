#!/usr/bin/env python3
"""Bounded GET-only Loki queries using a separately provisioned reader context."""

import argparse
import json
import os
import selectors
import shutil
import subprocess
import sys
import time
from urllib.parse import urlencode


def run_bounded(argv, *, timeout=45, stdout_limit=1024 * 1024, stderr_limit=64 * 1024):
    """Drain both pipes concurrently; never buffer more than each budget + 1."""
    deadline = time.monotonic() + timeout
    with subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:  # noqa: S603 -- argv, no shell
        try:
            with selectors.DefaultSelector() as selector:
                buffers = {process.stdout: bytearray(), process.stderr: bytearray()}
                limits = {process.stdout: stdout_limit, process.stderr: stderr_limit}
                for pipe in buffers:
                    selector.register(pipe, selectors.EVENT_READ)
                while selector.get_map():
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        raise TimeoutError("Query timed out")
                    for key, _ in selector.select(remaining):
                        pipe = key.fileobj
                        chunk = os.read(pipe.fileno(), min(65536, limits[pipe] + 1 - len(buffers[pipe])))
                        if not chunk:
                            selector.unregister(pipe)
                            continue
                        buffers[pipe].extend(chunk)
                        if len(buffers[pipe]) > limits[pipe]:
                            raise ValueError("Query response budget exceeded")
                code = process.wait(timeout=max(0.001, deadline - time.monotonic()))
                return subprocess.CompletedProcess(argv, code, bytes(buffers[process.stdout]), bytes(buffers[process.stderr]))
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()


def query_path(query, *, minutes=15, limit=20, now=None):
    if not 1 <= minutes <= 60 or not 1 <= limit <= 100 or not 1 <= len(query) <= 2048:
        raise ValueError("Use a 1–60 minute range, 1–100 results and a query of at most 2048 characters.")
    end = time.time_ns() if now is None else now
    parameters = urlencode({"query": query, "start": end - minutes * 60 * 10**9, "end": end, "limit": limit, "direction": "backward"})
    return "/api/v1/namespaces/observability/services/http:observability-query:8080/proxy/loki/api/v1/query_range?" + parameters


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True, help="A separately provisioned, least-privilege reader context")
    parser.add_argument("--query", required=True)
    parser.add_argument("--minutes", type=int, default=15)
    parser.add_argument("--limit", type=int, default=20)
    args = parser.parse_args()
    try:
        path = query_path(args.query, minutes=args.minutes, limit=args.limit)
    except ValueError as error:
        parser.error(str(error))
    kubectl = shutil.which("kubectl")
    if not kubectl:
        parser.error("kubectl is required")
    # No shell, arbitrary HTTP method, endpoint or administrative operation.
    try:
        result = run_bounded([kubectl, "--context", args.context, "get", "--raw", path])
        if result.returncode:
            print("Query failed; narrow its scope or check reader access.", file=sys.stderr)
            return 1
        document = json.loads(result.stdout)
    except (ValueError, TimeoutError, subprocess.TimeoutExpired):
        print("Query failed or exceeded the 1 MiB response budget; narrow its scope.", file=sys.stderr)
        return 1
    print(json.dumps(document))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
