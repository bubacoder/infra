#!/usr/bin/env python3
"""Generate a sanitized services profile example."""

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


def example_services(content: str) -> str:  # noqa: PLR0915 -- Explicit allowlist keeps private fields out.
    """Render only allowlisted services metadata; never copy environment values."""
    try:
        source = yaml.safe_load(content)
    except yaml.YAMLError:
        raise ValueError("Invalid services YAML") from None
    if not isinstance(source, dict) or not set(source) <= {"version", "backend", "kubernetes", "defaults", "services"}:
        raise ValueError("Unsupported services configuration")
    backend = source.get("backend", "compose")
    if backend not in {"compose", "kubernetes"}:
        raise ValueError("Unsupported backend")

    def settings(value: object, *, stack: bool, stack_name: str = "") -> dict:  # noqa: PLR0912 -- Validate each supported field.
        if value is None:
            return {}
        allowed = {"state", "note", "environment", "secrets"}
        if backend == "kubernetes":
            allowed |= {
                "converterConfig",
                "clusterEnvPath",
                "envOverlayPath",
                "applicationLogging",
                "loggingPolicy",
                "dependencyPolicy",
                "helperSecrets",
                "retireSecretKeys",
            }
        if not isinstance(value, dict) or not set(value) <= allowed:
            raise ValueError("Unsupported services settings")
        result: dict = {}
        if stack and "state" in value:
            state = value["state"]
            if not isinstance(state, str) or state not in {"up", "down", "pull", "restart", "recreate", "config", "logs"}:
                raise ValueError("Unsupported services state")
            result["state"] = state
        for field, choices in (("loggingPolicy", {"reject", "cluster"}), ("dependencyPolicy", {"reject", "app-retry"})):
            if field in value:
                if value[field] not in choices:
                    raise ValueError("Unsupported conversion policy")
                result[field] = value[field]
        for field in ("converterConfig", "clusterEnvPath", "envOverlayPath", "applicationLogging"):
            if field in value:
                if not isinstance(value[field], str) or not value[field]:
                    raise ValueError("Invalid conversion path")
                result[field] = {
                    "converterConfig": f"converter/{stack_name.rsplit('/', 1)[-1] if stack else 'common'}.yaml",
                    "clusterEnvPath": "example-cluster-env",
                    "envOverlayPath": "example-overlay",
                    "applicationLogging": "example-logging.yaml",
                }[field]
        for field in ("environment", "secrets", "helperSecrets"):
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
                    if not isinstance(entry, dict) or not set(entry) <= {"file", "composeSecret"} or not isinstance(entry.get("file"), str):
                        raise ValueError("Invalid services secret reference")
                    directory = f"{stack_name.rsplit('/', 1)[-1]}/" if stack else ""
                    sanitized[key] = {"file": f"secrets/{directory}{key}"}
                    if "composeSecret" in entry:
                        if field != "secrets" or not isinstance(entry["composeSecret"], str) or not entry["composeSecret"]:
                            raise ValueError("Invalid Compose secret reference")
                        sanitized[key]["composeSecret"] = key.removesuffix("_PATH").lower().replace("_", "-")
            result[field] = sanitized
        if "retireSecretKeys" in value:
            raise ValueError("Secret retirement requires manual review")
        return result

    result: dict = {}
    if "backend" in source:
        result["backend"] = backend
    if "version" in source:
        if type(source["version"]) is not int or source["version"] != 1:
            raise ValueError("Unsupported services version")
        result["version"] = 1
    if "kubernetes" in source:
        target = source["kubernetes"]
        if backend != "kubernetes" or not isinstance(target, dict) or set(target) != {"kubeconfig", "context", "stateDir"}:
            raise ValueError("Invalid Kubernetes target")
        if any(not isinstance(item, str) or not item for item in target.values()):
            raise ValueError("Invalid Kubernetes target")
        result["kubernetes"] = {"kubeconfig": "~/.kube/config", "context": "example", "stateDir": "state"}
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
        result["services"].append({name: None if entry is None else settings(entry, stack=True, stack_name=name)})
    return yaml.safe_dump(result, sort_keys=False)


def main() -> int:
    """Parse arguments and process the services file."""
    parser = argparse.ArgumentParser(
        description="Generate a sanitized services profile example.",
    )
    parser.add_argument("input_file", type=Path, help="Input services profile")
    parser.add_argument("output_file", type=Path, help="Output file")

    args = parser.parse_args()

    if not args.input_file.is_file():
        logger.error("Input profile not found")
        return 1

    try:
        if args.input_file.resolve() == args.output_file.resolve():
            logger.error("Input and output must be different files")
            return 1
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
