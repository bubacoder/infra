#!/usr/bin/env python3
"""Verify a generated file relay through live CRI, metadata and Loki.

This direct PoC uses a disposable emptyDir as its synthetic source: Konverter
only supports dedicated PVC sources, so labctl cannot deploy this fixture.
No application claims or existing workloads are modified.
"""

import argparse
import json
import os
import shutil
import subprocess
import tempfile
import time
import uuid
from pathlib import Path

import yaml

try:
    from .query import query_path
except ImportError:
    from query import query_path

PRODUCER_IMAGE = "alpine:3.24@sha256:be2656061b536c1883c4034790e21d0a09c5aaaf51968b89368a3c0371ea2c9a"
OWNER_LABEL = "infra.observability/test-owner"
APP = "synthetic-relay"


def fixture(objects, namespace, owner, marker):
    """Build a synthetic Pod around the unmodified generated relay container."""
    deployment = next(o for o in objects if o["kind"] == "Deployment")
    podspec = deployment["spec"]["template"]["spec"]
    relay = podspec["containers"][1]
    source = next(m["name"] for m in relay["volumeMounts"] if m["mountPath"] == "/relay-source-0")
    config = next(o for o in objects if o["kind"] == "ConfigMap" and "fluent-bit.conf" in o.get("data", {}))
    if config["metadata"]["namespace"] != namespace:
        raise ValueError("generated namespace differs from the selected target")
    volumes = [v for v in podspec["volumes"] if v["name"] != source]
    volumes.append({"name": source, "emptyDir": {"sizeLimit": "16Mi"}})
    producer = {
        "name": "synthetic-writer",
        "image": PRODUCER_IMAGE,
        "command": ["/bin/sh", "-c"],
        "args": [
            ': > /logs/events.log; sleep 15; i=0; while [ "$i" -lt 30 ]; do '
            'printf \'{"marker":"%s","seq":%s,"namespace":"attacker","container":"attacker"}\\n\' "$1" "$i" >> /logs/events.log; '
            "i=$((i+1)); sleep 1; done; sleep 120",
            "synthetic",
            marker,
        ],
        "volumeMounts": [{"name": source, "mountPath": "/logs"}],
        "resources": {"requests": {"cpu": "5m", "memory": "8Mi"}, "limits": {"cpu": "50m", "memory": "32Mi"}},
        "securityContext": {
            "runAsUser": 0,
            "runAsGroup": 0,
            "allowPrivilegeEscalation": False,
            "readOnlyRootFilesystem": True,
            "capabilities": {"drop": ["ALL"]},
        },
    }
    labels = {"app.kubernetes.io/instance": APP, OWNER_LABEL: owner}
    pod = {
        "apiVersion": "v1",
        "kind": "Pod",
        "metadata": {"name": "relay", "namespace": namespace, "labels": labels},
        "spec": {
            "automountServiceAccountToken": False,
            "restartPolicy": "Always",
            "containers": [producer, relay],
            "volumes": volumes,
        },
    }
    policy = {
        "apiVersion": "networking.k8s.io/v1",
        "kind": "NetworkPolicy",
        "metadata": {"name": "deny-egress", "namespace": namespace, "labels": {OWNER_LABEL: owner}},
        "spec": {"podSelector": {}, "policyTypes": ["Egress"], "egress": []},
    }
    config["metadata"]["labels"][OWNER_LABEL] = owner
    return config, policy, pod, relay["name"]


def main():  # noqa: PLR0915 -- one ownership-guarded acceptance sequence
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True)
    parser.add_argument("--cluster-uid", required=True)
    parser.add_argument("--konverter", required=True)
    parser.add_argument("--evidence-dir", required=True)
    args = parser.parse_args()
    kubectl = shutil.which("kubectl")
    if not kubectl:
        parser.error("kubectl is required")
    evidence = Path(args.evidence_dir)
    evidence.mkdir(mode=0o700, parents=True, exist_ok=True)
    owner = "relay-smoke-" + uuid.uuid4().hex
    namespace = "relay-smoke-" + owner[-12:]
    marker = owner + "-marker"
    receipt = evidence / (namespace + ".json")
    if receipt.exists():
        raise RuntimeError("synthetic receipt already exists; refusing to overwrite it")
    record = {"context": args.context, "clusterUID": args.cluster_uid, "namespace": namespace, "owner": owner, "objects": []}

    def save():
        temporary = receipt.with_suffix(".tmp")
        fd = os.open(temporary, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
        with os.fdopen(fd, "w") as stream:
            json.dump(record, stream, sort_keys=True)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, receipt)

    def kube(*argv, body=None, reader=False):
        prefix = [kubectl, "--context", args.context]
        if reader:
            prefix.append("--as=system:serviceaccount:observability:observability-reader")
        result = subprocess.run(  # noqa: S603 -- fixed kubectl, explicit target and synthetic inputs
            [*prefix, *argv],
            input=json.dumps(body) if body is not None else None,
            capture_output=True,
            text=True,
            timeout=150,
            check=False,
        )
        if result.returncode:
            raise RuntimeError(f"kubectl failed for {argv[:3]}: {result.stderr[:500]}")
        return result.stdout

    actual = kube("get", "namespace", "kube-system", "-o=jsonpath={.metadata.uid}")
    if actual != args.cluster_uid:
        raise RuntimeError("cluster UID mismatch; no resources created")
    existing = kube("get", "namespace", namespace, "--ignore-not-found", "-o=name")
    if existing.strip():
        raise RuntimeError("synthetic namespace already exists; no resources created")
    with tempfile.TemporaryDirectory(dir=evidence) as temp:
        folder = Path(temp)
        (folder / "compose.yaml").write_text(
            "name: synthetic\nservices:\n  app:\n    image: example.invalid/app:1\n    volumes: ['logs:/logs']\n"
            "    x-konverter:\n      applicationLogging:\n        relayRunAsRoot: true\n        files:\n"
            "          - name: events\n            mount: /logs\n            include: events.log\n            dedicated: true\n"
            "volumes:\n  logs: {}\n"
        )
        (folder / "converter.yaml").write_text(f"version: 1\nnamespace: {namespace}\n")
        subprocess.run(  # noqa: S603 -- explicitly supplied trusted converter, synthetic inputs
            [
                args.konverter,
                "--compose",
                str(folder / "compose.yaml"),
                "--output",
                str(folder / "output.yaml"),
                "--embedded-application-logging",
                "--config",
                str(folder / "converter.yaml"),
            ],
            capture_output=True,
            check=True,
            timeout=60,
        )
        objects = list(yaml.safe_load_all((folder / "output.yaml").read_text()))
        config, policy, pod, container = fixture(objects, namespace, owner, marker)

    save()
    print(f"Synthetic intent: {receipt}; namespace {namespace}; owner {owner}", flush=True)

    def create(obj):
        record["pending"] = {"kind": obj["kind"], "name": obj["metadata"]["name"]}
        save()
        created = json.loads(kube("create", "-f=-", "-o=json", body=obj))
        record["objects"].append({"kind": obj["kind"], "name": obj["metadata"]["name"], "uid": created["metadata"]["uid"]})
        record.pop("pending")
        save()
        return created

    ns = create(
        {
            "apiVersion": "v1",
            "kind": "Namespace",
            "metadata": {"name": namespace, "labels": {OWNER_LABEL: owner}},
        }
    )
    for obj in (config, policy, pod):
        kube("create", "--dry-run=server", "-f=-", body=obj)
        create(obj)
    kube("-n", namespace, "wait", "--for=condition=Ready", "pod/relay", "--timeout=120s")
    selector = f'{{namespace="{namespace}",app="{APP}",container="{container}"}} |= "{marker}"'
    deadline = time.monotonic() + 120
    records = []
    while time.monotonic() < deadline:
        response = json.loads(kube("get", "--raw", query_path(selector, minutes=5, limit=100), reader=True))
        records = [(stream["stream"], int(entry[0]), json.loads(entry[1])) for stream in response["data"]["result"] for entry in stream["values"]]
        if len(records) >= 3:
            break
        time.sleep(3)
    if len(records) < 3:
        raise RuntimeError("insufficient relay events; namespace and receipt retained")
    sequences = []
    for labels, timestamp, item in records:
        event = json.loads(item["parsed"]["log"])
        if (
            labels["namespace"] != namespace
            or labels["app"] != APP
            or labels["container"] != container
            or item["pod"] != "relay"
            or item["stream"] != "stdout"
            or event["marker"] != marker
            or event["namespace"] != "attacker"
            or abs(time.time_ns() - timestamp) > 300 * 10**9
        ):
            raise RuntimeError("synthetic identity, payload or timestamp mismatch; evidence retained")
        sequences.append(event["seq"])
    if len(sequences) != len(set(sequences)):
        raise RuntimeError("duplicate synthetic events observed; evidence retained")
    record["result"] = {"eventCount": len(sequences), "uniqueSequences": len(set(sequences)), "container": container}
    save()
    print(f"Verified {len(sequences)} unique synthetic events through CRI, Kubernetes metadata and Loki", flush=True)
    current = json.loads(kube("get", "namespace", namespace, "-o=json"))
    if current["metadata"]["uid"] != ns["metadata"]["uid"] or current["metadata"]["labels"].get(OWNER_LABEL) != owner:
        raise RuntimeError("namespace identity changed; no cleanup performed")
    kube(
        "delete",
        "--raw",
        "/api/v1/namespaces/" + namespace,
        "-f=-",
        body={
            "apiVersion": "v1",
            "kind": "DeleteOptions",
            "preconditions": {"uid": ns["metadata"]["uid"], "resourceVersion": current["metadata"]["resourceVersion"]},
        },
    )
    record["cleanup"] = "requested-with-uid-and-resourceVersion-preconditions"
    save()
    print(f"Requested deletion of exact synthetic namespace; receipt retained at {receipt}", flush=True)


if __name__ == "__main__":
    main()
