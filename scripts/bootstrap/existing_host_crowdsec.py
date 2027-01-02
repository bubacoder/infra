"""Production existing-host CrowdSec LAPI/agent projections.

This is deliberately separate from the acquisition-free bootstrap LAPI profile.
It renders no credentials and never reads live state. The caller supplies an
explicit, pre-allocated Service ClusterIP for the host-only LAPI forward.
"""

import hashlib
import ipaddress
import json
import re
import sys
from pathlib import Path

import yaml

from scripts.bootstrap.crowdsec import IMAGE, NAME, canonical_resources
from scripts.bootstrap.traefik import TraefikError, dns_name, storage_quantity

ROOT = Path(__file__).resolve().parents[2]
AGENT = NAME + "-agent"
MANAGER = "infra-bootstrap-crowdsec"
AGENT_MANAGER = "infra-bootstrap-crowdsec-agent"
FIELDS = {
    "name",
    "namespace",
    "storage_class",
    "lapi_storage_size",
    "agent_storage_size",
    "lapi_cluster_ip",
    "online_api",
    "console",
    "sharing",
    "lapi_resources",
    "agent_resources",
    "acquisition",
}
ACQUISITION_SOURCES = {"auth", "traefik"}


def _resources(value, field):
    if not isinstance(value, dict) or set(value) != {"requests", "limits"}:
        raise TraefikError(f"{field} requires explicit requests and limits.")
    result = {}
    for kind in ("requests", "limits"):
        group = value[kind]
        if not isinstance(group, dict) or set(group) != {"cpu", "memory"}:
            raise TraefikError(f"{field}.{kind} requires cpu and memory.")
        for name, quantity in group.items():
            pattern = r"[1-9][0-9]*m?" if name == "cpu" else r"[1-9][0-9]*(Mi|Gi)"
            if not isinstance(quantity, str) or not re.fullmatch(pattern, quantity):
                raise TraefikError(f"{field}.{kind}.{name} is invalid.")
        result[kind] = {
            "cpu": int(group["cpu"][:-1]) if group["cpu"].endswith("m") else int(group["cpu"]) * 1000,
            "memory": int(group["memory"][:-2]) * (1024 if group["memory"].endswith("Gi") else 1),
        }
    if any(result["requests"][key] > result["limits"][key] for key in ("cpu", "memory")):
        raise TraefikError(f"{field} requests must not exceed limits.")
    return canonical_resources(value)


def validate(request):
    if not isinstance(request, dict) or set(request) != FIELDS:
        raise TraefikError("Existing-host CrowdSec requires exactly the documented fields.")
    if not dns_name(request["name"]):
        raise TraefikError("Existing-host deployment name must be a DNS label.")
    namespace = request["namespace"]
    if not dns_name(namespace) or "." in namespace or namespace.startswith("kube-") or namespace == "default":
        raise TraefikError("Select a dedicated CrowdSec namespace.")
    if not dns_name(request["storage_class"]):
        raise TraefikError("Select an explicit CrowdSec storage_class.")
    for field in ("lapi_storage_size", "agent_storage_size"):
        storage_quantity(request[field])
    try:
        cluster_ip = ipaddress.IPv4Address(request["lapi_cluster_ip"])
    except (ipaddress.AddressValueError, TypeError):
        raise TraefikError("lapi_cluster_ip must be an explicit IPv4 address.") from None
    if cluster_ip.is_unspecified or cluster_ip.is_loopback or cluster_ip.is_multicast:
        raise TraefikError("lapi_cluster_ip must be a stable unicast ClusterIP.")
    if type(request["online_api"]) is not bool or type(request["sharing"]) is not bool or type(request["console"]) is not bool:
        raise TraefikError("online_api, sharing and console require explicit booleans.")
    if request["console"] and not request["online_api"]:
        raise TraefikError("Console enrollment requires the Central API.")
    sources = request["acquisition"]
    if not isinstance(sources, list) or not sources or set(sources) - ACQUISITION_SOURCES or len(sources) != len(set(sources)):
        raise TraefikError("Select unique acquisition sources from auth and traefik.")
    _resources(request["lapi_resources"], "lapi_resources")
    _resources(request["agent_resources"], "agent_resources")


def _labels(manager, name):
    return {"app.kubernetes.io/name": name, "app.kubernetes.io/managed-by": manager}


def _resource(kind, name, namespace, manager, api="v1", **fields):
    metadata = {"name": name, "labels": _labels(manager, NAME)}
    if kind != "Namespace":
        metadata["namespace"] = namespace
    return {"apiVersion": api, "kind": kind, "metadata": metadata, **fields}


def _configmap(name, namespace, manager, data):
    return _resource("ConfigMap", name, namespace, manager, data=data)


def _pvc(name, namespace, manager, storage_class, size):
    return _resource(
        "PersistentVolumeClaim",
        name,
        namespace,
        manager,
        spec={
            "accessModes": ["ReadWriteOnce"],
            "storageClassName": storage_class,
            "resources": {"requests": {"storage": storage_quantity(size)}},
        },
    )


def _security_context():
    return {
        "runAsUser": 65532,
        "runAsGroup": 1000,
        "runAsNonRoot": True,
        "fsGroup": 1000,
        "fsGroupChangePolicy": "OnRootMismatch",
        "seccompProfile": {"type": "RuntimeDefault"},
    }


def _container_security():
    return {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True, "capabilities": {"drop": ["ALL"]}}


def _engine(value, *, agent=False):
    config = {
        "common": {"daemonize": False, "log_media": "stdout", "log_level": "info"},
        "config_paths": {
            "config_dir": "/etc/crowdsec",
            "data_dir": "/var/lib/crowdsec/data" if agent else "/data",
            "simulation_path": "/etc/crowdsec/simulation.yaml" if agent else "/etc/crowdsec/simulation.yaml",
            "hub_dir": "/etc/crowdsec/hub" if agent else "/data/hub",
            "index_path": "/etc/crowdsec/hub/.index.json" if agent else "/data/hub/.index.json",
        },
        "cscli": {"output": "human", "color": "never"},
        "db_config": {
            "type": "sqlite",
            "db_path": "/var/lib/crowdsec/data/agent.db" if agent else "/data/crowdsec.db",
            "use_wal": True,
            "flush": {"max_items": 5000, "max_age": "7d"},
        },
        "prometheus": {"enabled": False},
    }
    if agent:
        config["prometheus"] = {"enabled": True, "level": "full", "listen_addr": "127.0.0.1", "listen_port": 6060}
        config["crowdsec_service"] = {
            "acquisition_path": "/etc/crowdsec/acquis.yaml",
            "acquisition_dir": "/etc/crowdsec/acquis.d",
            "parser_routines": 1,
        }
        config["api"] = {"client": {"credentials_path": "/etc/crowdsec/agent-credentials/local_api_credentials.yaml"}}
    else:
        config["api"] = {
            "client": {"credentials_path": "/data/local_api_credentials.yaml"},
            "server": {
                "listen_uri": "0.0.0.0:8080",
                "profiles_path": "/etc/crowdsec/profiles.yaml",
                "trusted_ips": ["127.0.0.1", "::1"],
                "console_path": "/data/console.yaml",
            },
        }
        if value["online_api"]:
            config["api"]["server"]["online_client"] = {
                "credentials_path": "/data/online_api_credentials.yaml",
                "sharing": value["sharing"],
            }
    return config


def _lapi_start():
    return (ROOT / "kubernetes/crowdsec/production-start.sh").read_text()


def _agent_start():
    return (ROOT / "kubernetes/crowdsec/agent-start.sh").read_text()


def _acquisition(sources):
    documents = []
    if "auth" in sources:
        documents.append(
            {
                "filenames": ["/host/var/log/auth.log"],
                "labels": {"type": "syslog"},
            }
        )
    if "traefik" in sources:
        documents.append(
            {
                "filenames": ["/host/var/log/pods/kube-system_traefik-*/*/*.log"],
                "labels": {"type": "containerd", "program": "traefik"},
            }
        )
    return "---\n".join(yaml.safe_dump(item, sort_keys=False) for item in documents)


def manifests(request, root=ROOT):
    """Return public manifests only; credentials are supplied by private roles."""
    validate(request)
    namespace = request["namespace"]
    deployment = request["name"]
    labels = {"infra.bootstrap/deployment": deployment}
    lapi_labels = {**_labels(MANAGER, NAME), **labels}
    agent_labels = {**_labels(AGENT_MANAGER, AGENT), **labels}

    def resource(kind, name, manager, api="v1", **fields):
        result = _resource(kind, name, namespace, manager, api, **fields)
        result["metadata"]["labels"].update(labels)
        return result

    lapi_config = _engine(request)
    lapi_cm = _configmap(
        NAME,
        namespace,
        MANAGER,
        {
            "config.yaml": yaml.safe_dump(lapi_config, sort_keys=False),
            "profiles.yaml": (root / "kubernetes/crowdsec/profiles.yaml").read_text(),
            "simulation.yaml": "simulation: false\n",
            "start.sh": _lapi_start(),
        },
    )
    lapi_cm["metadata"]["labels"] = lapi_labels
    lapi_pvc = _pvc(NAME, namespace, MANAGER, request["storage_class"], request["lapi_storage_size"])
    lapi_pvc["metadata"]["labels"] = lapi_labels
    lapi_service = _resource(
        "Service",
        NAME,
        namespace,
        MANAGER,
        spec={
            "type": "ClusterIP",
            "clusterIP": request["lapi_cluster_ip"],
            "selector": {"app.kubernetes.io/name": NAME},
            "ports": [{"name": "lapi", "port": 8080, "targetPort": "lapi"}],
        },
    )
    lapi_service["metadata"]["labels"] = lapi_labels
    lapi_cnp = _resource(
        "CiliumNetworkPolicy",
        NAME + "-host",
        namespace,
        MANAGER,
        api="cilium.io/v2",
        spec={
            "endpointSelector": {"matchLabels": {"app.kubernetes.io/name": NAME}},
            "ingress": [
                {
                    "fromEntities": ["host"],
                    "toPorts": [{"ports": [{"port": "8080", "protocol": "TCP"}]}],
                },
                {
                    "fromEndpoints": [{"matchLabels": {"app.kubernetes.io/name": AGENT}}],
                    "toPorts": [{"ports": [{"port": "8080", "protocol": "TCP"}]}],
                },
            ],
        },
    )
    lapi_cnp["metadata"]["labels"] = lapi_labels
    lapi_config_sha = hashlib.sha256(yaml.safe_dump(lapi_cm["data"]).encode()).hexdigest()
    lapi_deployment = resource(
        "Deployment",
        NAME,
        MANAGER,
        api="apps/v1",
        spec={
            "replicas": 1,
            "strategy": {"type": "Recreate"},
            "selector": {"matchLabels": {"app.kubernetes.io/name": NAME}},
            "template": {
                "metadata": {"labels": lapi_labels, "annotations": {"infra.bootstrap/config-sha256": lapi_config_sha}},
                "spec": {
                    "automountServiceAccountToken": False,
                    "securityContext": _security_context(),
                    "containers": [
                        {
                            "name": "crowdsec",
                            "image": IMAGE,
                            "command": ["/bin/sh", "/etc/crowdsec/start.sh"],
                            "env": [
                                {"name": "CROWDSEC_ONLINE_API", "value": str(request["online_api"]).lower()},
                                {"name": "CROWDSEC_CONSOLE", "value": str(request["console"]).lower()},
                            ],
                            "resources": _resources(request["lapi_resources"], "lapi_resources"),
                            "securityContext": _container_security(),
                            "ports": [{"name": "lapi", "containerPort": 8080}],
                            "volumeMounts": [
                                {"name": "config", "mountPath": "/etc/crowdsec", "readOnly": True},
                                {"name": "data", "mountPath": "/data"},
                                {"name": "tmp", "mountPath": "/tmp"},  # noqa: S108 -- private Pod emptyDir, not a controller path
                            ],
                            "startupProbe": {"httpGet": {"path": "/health", "port": "lapi"}, "periodSeconds": 5, "failureThreshold": 60},
                            "readinessProbe": {"httpGet": {"path": "/health", "port": "lapi"}, "periodSeconds": 5},
                            "livenessProbe": {"httpGet": {"path": "/health", "port": "lapi"}, "periodSeconds": 10},
                        }
                    ],
                    "volumes": [
                        {"name": "config", "configMap": {"name": NAME}},
                        {"name": "data", "persistentVolumeClaim": {"claimName": NAME}},
                        {"name": "tmp", "emptyDir": {"sizeLimit": "64Mi"}},
                    ],
                },
            },
        },
    )

    agent_config = _engine(request, agent=True)
    agent_cm = _configmap(
        AGENT,
        namespace,
        AGENT_MANAGER,
        {
            "config.yaml": yaml.safe_dump(agent_config, sort_keys=False),
            "profiles.yaml": (root / "kubernetes/crowdsec/profiles.yaml").read_text(),
            "simulation.yaml": "simulation: false\n",
            "acquis.yaml": _acquisition(request["acquisition"]),
            "start.sh": _agent_start(),
        },
    )
    agent_cm["metadata"]["labels"] = agent_labels
    agent_pvc = _pvc(AGENT, namespace, AGENT_MANAGER, request["storage_class"], request["agent_storage_size"])
    agent_pvc["metadata"]["labels"] = agent_labels
    agent_np = _resource(
        "NetworkPolicy",
        AGENT,
        namespace,
        AGENT_MANAGER,
        api="networking.k8s.io/v1",
        spec={
            "podSelector": {"matchLabels": {"app.kubernetes.io/name": AGENT}},
            "policyTypes": ["Ingress"],
        },
    )
    agent_np["metadata"]["labels"] = agent_labels
    agent_config_sha = hashlib.sha256(yaml.safe_dump(agent_cm["data"]).encode()).hexdigest()
    agent_init = {
        "name": "install-config",
        "image": IMAGE,
        "command": [
            "/bin/sh",
            "-c",
            "set -eu; umask 077; mkdir -p /var/lib/crowdsec/etc/acquis.d /var/lib/crowdsec/data; "
            "cp /bootstrap/config.yaml /bootstrap/profiles.yaml /bootstrap/simulation.yaml /bootstrap/acquis.yaml /bootstrap/start.sh /var/lib/crowdsec/etc/; "
            "chmod 0600 /var/lib/crowdsec/etc/config.yaml /var/lib/crowdsec/etc/acquis.yaml",
        ],
        "securityContext": _container_security(),
        "resources": {"requests": {"cpu": "10m", "memory": "16Mi"}, "limits": {"cpu": "100m", "memory": "64Mi"}},
        "volumeMounts": [
            {"name": "state", "mountPath": "/var/lib/crowdsec"},
            {"name": "bootstrap", "mountPath": "/bootstrap", "readOnly": True},
        ],
    }
    agent_deployment = resource(
        "Deployment",
        AGENT,
        AGENT_MANAGER,
        api="apps/v1",
        spec={
            "replicas": 1,
            "strategy": {"type": "Recreate"},
            "selector": {"matchLabels": {"app.kubernetes.io/name": AGENT}},
            "template": {
                "metadata": {"labels": agent_labels, "annotations": {"infra.bootstrap/config-sha256": agent_config_sha}},
                "spec": {
                    "automountServiceAccountToken": False,
                    "securityContext": {**_security_context(), "supplementalGroups": [4, 0]},
                    "initContainers": [agent_init],
                    "containers": [
                        {
                            "name": "crowdsec-agent",
                            "image": IMAGE,
                            "command": ["/bin/sh", "/etc/crowdsec/start.sh"],
                            "resources": _resources(request["agent_resources"], "agent_resources"),
                            "securityContext": _container_security(),
                            "volumeMounts": [
                                {"name": "state", "mountPath": "/etc/crowdsec", "subPath": "etc"},
                                {"name": "state", "mountPath": "/var/lib/crowdsec/data", "subPath": "data"},
                                {"name": "host-log", "mountPath": "/host/var/log", "readOnly": True},
                                {"name": "agent-credentials", "mountPath": "/etc/crowdsec/agent-credentials", "readOnly": True},
                                {"name": "tmp", "mountPath": "/tmp"},  # noqa: S108 -- private Pod emptyDir
                            ],
                            "startupProbe": {
                                "exec": {"command": ["/bin/sh", "-c", "cscli -c /etc/crowdsec/config.yaml lapi status >/dev/null 2>&1"]},
                                "periodSeconds": 5,
                                "timeoutSeconds": 10,
                                "failureThreshold": 60,
                            },
                            "readinessProbe": {
                                "exec": {"command": ["/bin/sh", "-c", "cscli -c /etc/crowdsec/config.yaml lapi status >/dev/null 2>&1"]},
                                "periodSeconds": 30,
                                "timeoutSeconds": 10,
                            },
                        }
                    ],
                    "volumes": [
                        {"name": "state", "persistentVolumeClaim": {"claimName": AGENT}},
                        {"name": "bootstrap", "configMap": {"name": AGENT}},
                        {"name": "host-log", "hostPath": {"path": "/var/log", "type": "Directory"}},
                        {
                            "name": "agent-credentials",
                            "secret": {"secretName": AGENT + "-api", "defaultMode": 0o440},
                        },
                        {"name": "tmp", "emptyDir": {"sizeLimit": "64Mi"}},
                    ],
                },
            },
        },
    )
    # The host-firewall production profile intentionally does not install a
    # Traefik plugin. Keep publicaccess-k3s header-only.
    objects = {
        "namespace": _resource("Namespace", namespace, "", MANAGER),
        "configmap": lapi_cm,
        "pvc": lapi_pvc,
        "service": lapi_service,
        "ciliumnetworkpolicy": lapi_cnp,
        "deployment": lapi_deployment,
        "agent-configmap": agent_cm,
        "agent-pvc": agent_pvc,
        "agent-networkpolicy": agent_np,
        "agent-deployment": agent_deployment,
    }
    objects["namespace"]["metadata"]["labels"] = {**_labels(MANAGER, NAME), **labels}
    return {"k3s-crowdsec-" + name + ".yaml": yaml.safe_dump(obj, sort_keys=False) for name, obj in objects.items()}


def prepare(request, root=ROOT):
    """Validate JSON-compatible input and return public manifests."""
    if not isinstance(request, dict) or set(request) != FIELDS:
        raise TraefikError("Invalid existing-host CrowdSec request.")
    rendered = manifests(request, root)
    return {"manifests": rendered}


def main():
    try:
        result = prepare(json.load(sys.stdin))
    except (ValueError, KeyError, TypeError, OSError, UnicodeError, TraefikError):
        print("Existing-host CrowdSec inputs are invalid.", file=sys.stderr)
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    sys.exit(main())
