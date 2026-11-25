"""Reuse the existing value-aware public-resource verifier."""

import importlib.util
import re
from decimal import Decimal
from pathlib import Path

SOURCE = Path(__file__).resolve().parents[2] / "k3s_crowdsec/filter_plugins/bootstrap_resources.py"
SPEC = importlib.util.spec_from_file_location("infra_public_resource_subset", SOURCE)
MODULE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MODULE)
QUANTITY = re.compile(r"^([+-]?(?:\d+(?:\.\d*)?|\.\d+))([eE][+-]?\d+|[numkKMGTPE]i?|)$")
DECIMAL = {"n": -9, "u": -6, "m": -3, "": 0, "k": 3, "K": 3, "M": 6, "G": 9, "T": 12, "P": 15, "E": 18}


def quantity(value):
    match = QUANTITY.fullmatch(str(value))
    if not match:
        raise ValueError("Invalid Kubernetes quantity")
    number, suffix = match.groups()
    if suffix.endswith("i"):
        multiplier = Decimal(1024) ** ("KMGTPE".index(suffix[0]) + 1)
    elif len(suffix) > 1 and suffix[0] in "eE":
        multiplier = Decimal(10) ** int(suffix[1:])
    else:
        multiplier = Decimal(10) ** DECIMAL[suffix]
    return Decimal(number) * multiplier


def quantity_equal(left, right):
    return quantity(left) == quantity(right)


def resource_subset(expected, actual, path=()):
    if isinstance(expected, dict):
        return isinstance(actual, dict) and all(
            key in actual and resource_subset(value, actual[key], (*path, key)) for key, value in expected.items()
        )
    if isinstance(expected, list):
        return (
            isinstance(actual, list)
            and len(expected) == len(actual)
            and all(resource_subset(left, right, path) for left, right in zip(expected, actual, strict=True))
        )
    if (
        len(path) >= 3
        and path[-3] == "resources"
        and path[-2] in {"requests", "limits"}
        and path[-1] in {"cpu", "memory", "storage", "ephemeral-storage"}
    ):
        return quantity_equal(expected, actual)
    return MODULE.resource_subset(expected, actual)


class FilterModule:
    def filters(self):
        return {"bootstrap_resource_subset": resource_subset, "bootstrap_quantity_equal": quantity_equal, "bootstrap_resource_refs": resource_refs}


def resource_refs(uids):
    versions = {
        "ConfigMap": "v1",
        "Service": "v1",
        "ServiceAccount": "v1",
        "PersistentVolumeClaim": "v1",
        "Deployment": "apps/v1",
        "DaemonSet": "apps/v1",
        "Role": "rbac.authorization.k8s.io/v1",
        "RoleBinding": "rbac.authorization.k8s.io/v1",
        "ClusterRole": "rbac.authorization.k8s.io/v1",
        "ClusterRoleBinding": "rbac.authorization.k8s.io/v1",
        "NetworkPolicy": "networking.k8s.io/v1",
        "CiliumNetworkPolicy": "cilium.io/v2",
        "IngressRoute": "traefik.io/v1alpha1",
    }
    items = []
    for key in uids:
        kind, name = key.split("/")
        items.append({"apiVersion": versions[kind], "kind": kind, "metadata": {"name": name}})
    return {"apiVersion": "v1", "kind": "List", "items": items}
