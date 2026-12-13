#!/usr/bin/env python3
"""Generate a services profile example with name-based masking."""

import argparse
import json
import logging
import re
import sys
from pathlib import Path

import yaml

logging.basicConfig(level=logging.INFO, format="%(message)s")
logger = logging.getLogger(__name__)

SENSITIVE_VARS_TO_MASK = ("KEY", "USERNAME", "PASSWORD", "PASSPHRASE", "TOKEN", "SECRET", "SENSITIVE")
MASKED_VALUE = "use-some-very-secure-value-here"

SENSITIVE_VARS_TO_GENERALIZE: dict[str, str] = {
    "TIMEZONE": "Etc/UTC",
    "MYDOMAIN_TLS_SANS": "*.${MYDOMAIN}",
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
    """Render services metadata, masking environment values by variable name."""
    try:
        source = yaml.safe_load(content)
        root = yaml.compose(content, Loader=yaml.SafeLoader)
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
                "embeddedApplicationLogging",
                "loggingPolicy",
                "dependencyPolicy",
                "helperSecrets",
                "retireSecretKeys",
            }
        if not isinstance(value, dict) or not set(value) <= allowed:
            raise ValueError("Unsupported services settings")
        result: dict = {}
        if "embeddedApplicationLogging" in value:
            if not isinstance(value["embeddedApplicationLogging"], bool):
                raise ValueError("Invalid embedded application logging selection")
            result["embeddedApplicationLogging"] = value["embeddedApplicationLogging"]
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
        for field in ("converterConfig", "clusterEnvPath", "envOverlayPath"):
            if field in value:
                if not isinstance(value[field], str) or not value[field]:
                    raise ValueError("Invalid conversion path")
                result[field] = {
                    "converterConfig": f"converter/{stack_name.rsplit('/', 1)[-1] if stack else 'common'}.yaml",
                    "clusterEnvPath": "example-cluster-env",
                    "envOverlayPath": "example-overlay",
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
                    normalized = key.upper()
                    generalized = get_generalized_value(normalized)
                    if "SECRET_PATH" in normalized:
                        sanitized[key] = entry
                    elif generalized is not None:
                        sanitized[key] = generalized
                    elif any(sensitive in normalized for sensitive in SENSITIVE_VARS_TO_MASK):
                        sanitized[key] = MASKED_VALUE
                    else:
                        sanitized[key] = entry
                else:
                    if not isinstance(entry, dict) or not set(entry) <= {"file", "path", "composeSecret"}:
                        raise ValueError("Invalid services secret reference")
                    if "composeSecret" in entry:
                        if field != "secrets" or not isinstance(entry["composeSecret"], str) or not entry["composeSecret"]:
                            raise ValueError("Invalid Compose secret reference")
                        if ("file" in entry) == ("path" in entry):
                            raise ValueError("Invalid services secret reference")
                        path = entry.get("path", entry.get("file"))
                        if not isinstance(path, str) or not path:
                            raise ValueError("Invalid services secret reference")
                        sanitized[key] = {"path": path, "composeSecret": entry["composeSecret"]}
                    else:
                        if set(entry) != {"file"} or not isinstance(entry["file"], str) or not entry["file"]:
                            raise ValueError("Invalid services secret reference")
                        sanitized[key] = {"file": entry["file"]}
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
    replacements: list[tuple[int, int, str]] = []
    seen: set[int] = set()

    def collect(node: yaml.Node, original: object, rendered: object) -> None:
        if id(node) in seen:
            raise ValueError("YAML aliases require manual review")
        seen.add(id(node))
        if isinstance(node, yaml.MappingNode):
            for key_node, value_node in node.value:
                key = key_node.value
                if key_node.tag == "tag:yaml.org,2002:merge" or key == "<<":
                    raise ValueError("YAML merge keys require manual review")
                if key == "file" and "path" in rendered and "composeSecret" in rendered:
                    replacements.append((key_node.start_mark.index, key_node.end_mark.index, "path"))
                    collect(value_node, original[key], rendered["path"])
                elif key in original and key in rendered:
                    collect(value_node, original[key], rendered[key])
        elif isinstance(node, yaml.SequenceNode):
            for child, old, new in zip(node.value, original, rendered, strict=True):
                collect(child, old, new)
        elif original != rendered:
            if not isinstance(node, yaml.ScalarNode) or not isinstance(rendered, str):
                raise TypeError("Unsupported replacement")
            start, end = node.start_mark.index, node.end_mark.index
            raw = content[start:end]
            if node.style in {"|", ">"} or raw.startswith(("&", "!")) or "\n" in raw or "\r" in raw:
                raise ValueError("Complex scalar requires manual review")
            if node.style == "'":
                replacement = "'" + rendered.replace("'", "''") + "'"
            elif node.style == '"' or rendered.startswith("*"):
                replacement = json.dumps(rendered, ensure_ascii=False)
            else:
                replacement = rendered
            replacements.append((start, end, replacement))

    collect(root, source, result)
    for start, end, replacement in sorted(replacements, reverse=True):
        content = content[:start] + replacement + content[end:]
    return content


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
        with args.input_file.open(newline="") as input_file:
            output = example_services(input_file.read())
    except (TypeError, ValueError, OSError):
        logger.error("Cannot generate example from input")  # noqa: TRY400 - input errors may contain private values
        return 1

    try:
        args.output_file.parent.mkdir(parents=True, exist_ok=True)
        with args.output_file.open("w", newline="") as output_file:
            output_file.write(output)
    except OSError:
        logger.error("Cannot write example output")  # noqa: TRY400 - paths may be private
        return 1

    return 0


if __name__ == "__main__":
    sys.exit(main())
