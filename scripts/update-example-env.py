#!/usr/bin/env python3
"""Create a sanitized example from a Docker services manifest."""

import argparse
import re
from pathlib import Path

import yaml


def checked_names(values: dict) -> dict:
    if not isinstance(values, dict) or any(not isinstance(name, str) or not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", name) for name in values):
        raise ValueError("Invalid setting names")
    return values


def sanitize_settings(settings: dict) -> dict:
    """Keep setting names, but never export operator values or secret paths."""
    result = {}
    if "environment" in settings:
        result["environment"] = dict.fromkeys(checked_names(settings["environment"]), "example-value")
    if "secrets" in settings:
        result["secrets"] = {name: {"file": "./secrets/example-secret"} for name in checked_names(settings["secrets"])}
    return result


def sanitize_manifest(manifest: dict) -> dict:
    """Export supported manifest structure without comments or operator notes."""
    result = {}
    if "version" in manifest:
        if type(manifest["version"]) is not int or manifest["version"] != 1:
            raise ValueError("Invalid manifest version")
        result["version"] = 1
    if "defaults" in manifest:
        result["defaults"] = sanitize_settings(manifest["defaults"])
    result["services"] = []
    for service in manifest["services"]:
        if len(service) != 1:
            raise ValueError("Each service must contain exactly one stack")
        name, settings = next(iter(service.items()))
        if not isinstance(name, str) or not re.fullmatch(r"[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+", name):
            raise ValueError("Invalid stack name")
        if settings is None:
            result["services"].append({name: None})
            continue
        sanitized = sanitize_settings(settings)
        if "state" in settings:
            if settings["state"] not in ("up", "down", "pull", "restart", "recreate", "config", "logs"):
                raise ValueError("Invalid service state")
            sanitized = {"state": settings["state"], **sanitized}
        result["services"].append({name: sanitized})
    return result


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("input_file", type=Path)
    parser.add_argument("output_file", type=Path)
    args = parser.parse_args()
    manifest = yaml.safe_load(args.input_file.read_text())
    output = yaml.safe_dump(sanitize_manifest(manifest), sort_keys=False)
    args.output_file.parent.mkdir(parents=True, exist_ok=True)
    args.output_file.write_text(output)


if __name__ == "__main__":
    main()
