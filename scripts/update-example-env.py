#!/usr/bin/env python3
"""Generate a sanitized Docker services example."""

import argparse
import logging
import re
import sys
from pathlib import Path

import yaml

logging.basicConfig(level=logging.INFO, format="%(message)s")
logger = logging.getLogger(__name__)

SENSITIVE_VARS_TO_GENERALIZE: dict[str, str] = {
    "TIMEZONE": "Etc/UTC",
    "MYDOMAIN": "example.com",
    "LOCATION_CITY": "Greenwich",
    "LOCATION_LATITUDE": "51.48",
    "LOCATION_LONGITUDE": "0.00",
    "ADMIN_USER": "admin",
    "ADMIN_EMAIL": "root@localhost",
    "ADMIN_DISPLAYNAME": "AdminUser",
    "IP": "xxx.xxx.xxx.xxx",
}


def get_generalized_value(variable_name: str) -> str | None:
    """Find a generalized value for a variable if it matches a known pattern.

    Treats underscore as a word boundary, so SERVER_IP will match IP.
    Returns the generalized value if a match is found, None otherwise.
    """
    for key, value in SENSITIVE_VARS_TO_GENERALIZE.items():
        # Use custom boundaries: not preceded/followed by alphanumeric (treats _ as boundary)
        pattern = rf"(?<![a-zA-Z0-9]){re.escape(key)}(?![a-zA-Z0-9])"
        if re.search(pattern, variable_name):
            return value
    return None


def example_services(content: str) -> str:
    """Render only allowlisted services metadata; never copy environment values."""
    try:
        source = yaml.safe_load(content)
    except yaml.YAMLError:
        raise ValueError("Invalid services YAML") from None
    if not isinstance(source, dict) or not set(source) <= {"version", "backend", "defaults", "services"}:
        raise ValueError("Unsupported services configuration")
    if "backend" in source and source["backend"] != "compose":
        raise ValueError("Docker example requires compose backend")

    def settings(value: object, *, stack: bool) -> dict:
        if value is None:
            return {}
        if not isinstance(value, dict) or not set(value) <= {"state", "note", "environment", "secrets"}:
            raise ValueError("Unsupported services settings")
        result: dict = {}
        if stack and "state" in value:
            state = value["state"]
            if not isinstance(state, str) or state not in {"up", "down", "pull", "restart", "recreate", "config", "logs"}:
                raise ValueError("Unsupported services state")
            result["state"] = state
        for field in ("environment", "secrets"):
            if field not in value:
                continue
            entries = value[field]
            if not isinstance(entries, dict):
                raise TypeError("Invalid services variables")
            sanitized = {}
            for key, entry in entries.items():
                if not isinstance(key, str) or not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key):
                    raise ValueError("Invalid services variable name")
                if field == "environment":
                    if not isinstance(entry, str):
                        raise ValueError("Invalid services environment value")
                    sanitized[key] = get_generalized_value(key.upper()) or "example-value"
                else:
                    if not isinstance(entry, dict) or set(entry) != {"file"} or not isinstance(entry["file"], str):
                        raise ValueError("Invalid services secret reference")
                    sanitized[key] = {"file": f"secrets/{key.lower()}"}
            result[field] = sanitized
        return result

    result: dict = {}
    if "backend" in source:
        result["backend"] = "compose"
    if "version" in source:
        if type(source["version"]) is not int or source["version"] != 1:
            raise ValueError("Unsupported services version")
        result["version"] = 1
    if "defaults" in source:
        result["defaults"] = settings(source["defaults"], stack=False)
    services = source.get("services")
    if not isinstance(services, list):
        raise TypeError("Invalid services list")
    result["services"] = []
    for item in services:
        if not isinstance(item, dict) or len(item) != 1:
            raise ValueError("Invalid services entry")
        name, entry = next(iter(item.items()))
        if not isinstance(name, str) or not re.fullmatch(r"[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+", name):
            raise ValueError("Invalid stack name")
        result["services"].append({name: None if entry is None else settings(entry, stack=True)})
    return yaml.safe_dump(result, sort_keys=False)


def main() -> int:
    """Parse arguments and process the services file."""
    parser = argparse.ArgumentParser(
        description="Generate a sanitized Docker services example.",
    )
    parser.add_argument("input_file", type=Path, help="Input Docker services file")
    parser.add_argument("output_file", type=Path, help="Output file")

    args = parser.parse_args()

    if not args.input_file.is_file():
        logger.error(f"Input file not found: {args.input_file}")
        return 1

    try:
        output = example_services(args.input_file.read_text())
    except (TypeError, ValueError, OSError):
        logger.error("Cannot generate example from input")  # noqa: TRY400 - input errors may contain private values
        return 1

    try:
        args.output_file.parent.mkdir(parents=True, exist_ok=True)
        args.output_file.write_text(output)
    except OSError:
        logger.error("Cannot write example output")  # noqa: TRY400 - paths may be private
        return 1

    return 0


if __name__ == "__main__":
    sys.exit(main())
