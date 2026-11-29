#!/usr/bin/env python3
"""Explicit, retained labctl Homepage acceptance; never deletes cluster resources."""

# ruff: noqa: S603 -- fixed argv tools, explicit targets, no shell execution

import argparse
import hashlib
import ipaddress
import json
import os
import re
import shutil
import subprocess
import time
from pathlib import Path
from urllib.parse import urlencode

import yaml

ROOT = Path(__file__).resolve().parents[1]
STACKS = ("core/homepage", "dev/httpbin")
FIXTURE = ROOT / "tests/fixtures/homepage-kubernetes"


class CommandError(RuntimeError):
    def __init__(self, command, result):
        super().__init__(f"{Path(command).name} failed; preserve receipts")
        self.stdout = result.stdout
        self.stderr = result.stderr


def run(argv, *, env=None, data=None, allowed=(0,), timeout=240):
    result = subprocess.run(argv, input=data, capture_output=True, text=True, env=env, timeout=timeout, check=False)
    if result.returncode not in allowed:
        raise CommandError(argv[0], result)
    return result


def digest(data):
    return hashlib.sha256(data).hexdigest()


def fingerprints(directory):
    return {str(p.relative_to(directory)): digest(p.read_bytes()) for p in sorted(directory.rglob("*")) if p.is_file()}


def prepare(directory, namespace, inventory_path):
    """Offline staging: copies public tracked inputs, never reads Docker env files."""
    if not re.fullmatch(r"labctl-acceptance-homepage-[a-z0-9](?:[a-z0-9-]*[a-z0-9])?", namespace) or len(namespace) > 63:
        raise ValueError("Use a non-system labctl-acceptance-homepage-* namespace")
    web_namespace = namespace + "-web"
    if len(web_namespace) > 63:
        raise ValueError("Leave room for the -web test namespace suffix")
    if directory.exists():
        raise ValueError("State directory already exists; preserve it and use up/verify/down")
    inventory = yaml.safe_load(inventory_path.read_text())
    media = inventory["exports"]["media"]
    if inventory["version"] != 1 or media["access"] != "read-only":
        raise ValueError("Expected a versioned, read-only media NFS inventory")
    directory.mkdir(mode=0o700)
    workspace = directory / "workspace"
    for stack in STACKS:
        source = ROOT / "docker" / stack
        destination = workspace / "docker" / stack
        destination.mkdir(parents=True)
        shutil.copyfile(source / f"{source.name}.yaml", destination / f"{source.name}.yaml")
    homepage = workspace / "docker/core/homepage"
    for name in ("kubernetes.yaml", "kubernetes-access.yaml"):
        shutil.copyfile(ROOT / "docker/core/homepage" / name, homepage / name)
    shutil.copytree(ROOT / "docker/core/homepage/kubernetes-config", homepage / "kubernetes-config")
    shutil.copytree(FIXTURE / "config", homepage / "config")
    shutil.copyfile(FIXTURE / "check.mjs", workspace / "check.mjs")
    shutil.copyfile(FIXTURE / "icon.svg", workspace / "icon.svg")
    domain = f"{namespace}.invalid"
    icons = media["source"] + "/homepage-icons"
    backgrounds = media["source"] + "/backgrounds"
    exports = {}
    for name in ("homepage-icons", "backgrounds"):
        exports[name] = {
            "source": media["source"] + "/" + name,
            "serverPath": media["serverPath"] + "/" + name,
            "access": "read-only",
            "capacity": "1Gi",
        }
    nfs = {key: inventory[key] for key in ("version", "server", "clients", "dataRoots", "backingMounts")}
    nfs["exports"] = exports
    (workspace / "nfs.yaml").write_text(yaml.safe_dump(nfs, sort_keys=False))
    config = {
        "version": 1,
        "networkPolicy": "cilium",
        "homepageDiscovery": True,
        "stackProfile": {"file": "kubernetes.yaml", "missing": "ignore"},
        "nfsInventory": "nfs.yaml",
        "traefik": {
            "namespace": "kube-system",
            "podSelector": {
                "app.kubernetes.io/name": "traefik",
                "app.kubernetes.io/instance": "traefik-kube-system",
            },
        },
        "storage": {
            "createClaims": True,
            "defaultSize": "1Gi",
            "storageClass": "local-path",
            "bindClaims": {"/labctl-acceptance/volumes/homepage/logs": "homepage-logs"},
        },
    }
    # Only Homepage has the logs bind. Keep the common and app-specific sections disjoint.
    storage = config.pop("storage")
    (workspace / "common.yaml").write_text(yaml.safe_dump(config, sort_keys=False))
    (workspace / "homepage.yaml").write_text(yaml.safe_dump({"version": 1, "namespace": namespace, "storage": storage}, sort_keys=False))
    (workspace / "httpbin.yaml").write_text(yaml.safe_dump({"version": 1, "namespace": web_namespace}, sort_keys=False))
    environment = {
        "MYDOMAIN": domain,
        "TIMEZONE": "UTC",
        "HOMEPAGE_ICONS": icons,
        "HOMEPAGE_ASSETS_MODE": "ro",
        "STORAGE_BACKGROUNDS": backgrounds,
        "DOCKER_VOLUMES": "/labctl-acceptance/volumes",
    }
    if any("\n" in v or "\r" in v or "\x00" in v for v in environment.values()):
        raise ValueError("Invalid acceptance environment metadata")
    (workspace / "env").mkdir()
    (workspace / "env/.env").write_text("".join(f"{k}={v}\n" for k, v in environment.items()))
    plan = {
        "namespace": namespace,
        "webNamespace": web_namespace,
        "domain": domain,
        "icons": icons,
        "icon": f"{namespace}.svg",
        "workspaceHashes": fingerprints(workspace),
    }
    (directory / "plan.json").write_text(json.dumps(plan, indent=2) + "\n")
    (directory / "receipts").mkdir(mode=0o700)
    return plan


def kube(args, *argv, data=None, allowed=(0,)):
    return run(
        ["kubectl", "--kubeconfig", str(args.kubeconfig), "--context", args.context, "--request-timeout=30s", *argv], data=data, allowed=allowed
    )


def labctl(args, plan, operation, stack):
    workspace = args.state_dir / "workspace"
    argv = [
        str(args.labctl),
        "service",
        operation,
        stack,
        "--backend",
        "kubernetes",
        "--kubeconfig",
        str(args.kubeconfig),
        "--context",
        args.context,
        "--state-dir",
        str(args.state_dir / "receipts"),
        "--timeout",
        "4m",
    ]
    if operation == "up":
        argv += [
            "--konverter",
            str(args.konverter),
            "--converter-config",
            str(workspace / "common.yaml"),
            "--cluster-env-path",
            str(workspace / "env"),
        ]
        argv += ["--converter-config", str(workspace / f"{stack.split('/')[-1]}.yaml")]
    run(argv, env={**os.environ, "LABCTL_ROOT": str(workspace), "TMPDIR": str(args.state_dir / "tmp")}, timeout=None)


def seed_icon(directory, plan):
    icon = Path(plan["icons"]) / plan["icon"]
    expected = (directory / "workspace/icon.svg").read_bytes()
    if icon.parent.is_symlink() or icon.is_symlink():
        raise ValueError("Synthetic icon and its directory must not be symlinks")
    if icon.exists():
        if icon.read_bytes() != expected:
            raise ValueError("Synthetic icon collision; never overwrite existing assets")
    else:
        with icon.open("xb") as file:
            file.write(expected)
        icon.chmod(0o644)


def verify_receipts(args, *, allow_partial=False):
    found = []
    for stack in STACKS:
        path = args.state_dir / "receipts" / (stack.encode().hex() + ".json")
        if allow_partial and not path.exists():
            continue
        receipt = json.loads(path.read_text())
        found.append(stack)
        if receipt["stack"] != stack or receipt["clusterUID"] != args.cluster_uid or not receipt["owner"]:
            raise ValueError("Receipt identity mismatch")
        for ref in receipt["resources"]:
            group, _, _ = ref["apiVersion"].rpartition("/")
            resource = ref["kind"] + ("." + group if group else "")
            argv = ["get", resource, ref["name"], "--ignore-not-found", "-o", "json"]
            if ref.get("namespace"):
                argv += ["-n", ref["namespace"]]
            output = kube(args, *argv).stdout
            if not output.strip() and allow_partial and not ref.get("uid"):
                continue
            if not output.strip():
                raise ValueError("Receipt resource missing; preserve recovery evidence")
            obj = json.loads(output)
            meta = obj["metadata"]
            uid = ref.get("uid")
            if not meta.get("uid") or (uid and meta["uid"] != uid) or (not uid and not allow_partial):
                raise ValueError("Receipt UID mismatch; preserve recovery evidence")
            if (ref["kind"] != "Namespace" or not uid) and (
                meta.get("labels", {}).get("labctl.misiko.li/owner") != receipt["owner"]
                or meta.get("labels", {}).get("labctl.misiko.li/managed-by") != "labctl"
                or meta.get("annotations", {}).get("labctl.misiko.li/stack") != stack
            ):
                raise ValueError("Resource ownership mismatch")
    if not found:
        raise ValueError("No test receipts found; nothing may be adopted")
    return found


def verify(args, plan):
    namespace = plan["namespace"]
    web_namespace = plan["webNamespace"]
    verify_receipts(args)
    for target, deployment in ((namespace, "homepage"), (web_namespace, "httpbin")):
        kube(args, "-n", target, "rollout", "status", f"deployment/{deployment}", "--timeout=180s")
    marker = f"homepage-iac-{time.time_ns()}"
    script = (args.state_dir / "workspace/check.mjs").read_text()
    result = kube(
        args,
        "-n",
        namespace,
        "exec",
        "-i",
        "deployment/homepage",
        "--",
        "node",
        "--input-type=module",
        "-",
        namespace,
        web_namespace,
        plan["icon"],
        data=script,
    )
    summary = json.loads(result.stdout)
    deployment = json.loads(kube(args, "-n", namespace, "get", "deployment", "homepage", "-o", "json").stdout)
    account = deployment["spec"]["template"]["spec"]["serviceAccountName"]
    subject = f"system:serviceaccount:{namespace}:{account}"
    if kube(args, "auth", "can-i", "list", "pods", "-n", web_namespace, f"--as={subject}").stdout.strip() != "yes":
        raise ValueError("Cross-namespace pod read was not verified")
    for verb, resource in (("get", "secrets"), ("create", "deployments.apps")):
        check = kube(args, "auth", "can-i", verb, resource, "-n", namespace, f"--as={subject}", allowed=(0, 1))
        if check.returncode != 1 or check.stdout.strip() != "no":
            raise ValueError("Expected RBAC denial was not verified")
    # Test-only .invalid routes use Traefik's default certificate: do not claim TLS trust.
    for hostname in (f"home.{plan['domain']}", f"httpbin.{plan['domain']}"):
        response = run(
            [
                "curl",
                "--noproxy",
                "*",
                "-skS",
                "--max-time",
                "20",
                "--resolve",
                f"{hostname}:443:{args.ingress_ip}",
                "-o",
                "/dev/null",
                "-w",
                "%{http_code}",
                f"https://{hostname}/",
            ]
        )
        if response.stdout != "200":
            raise ValueError("Isolated route did not return 200")
    hostname = f"httpbin.{plan['domain']}"
    event = run(
        [
            "curl",
            "--noproxy",
            "*",
            "-skS",
            "--max-time",
            "20",
            "--resolve",
            f"{hostname}:443:{args.ingress_ip}",
            "-o",
            "/dev/null",
            "-w",
            "%{http_code}",
            f"https://{hostname}/anything/{marker}",
        ]
    )
    if event.stdout != "200":
        raise ValueError("Synthetic httpbin event request failed")
    query = f'{{namespace="{web_namespace}",app="httpbin"}} |= "{marker}"'
    end = time.time_ns()
    params = urlencode({"query": query, "start": end - 15 * 60 * 10**9, "end": end + 120 * 10**9, "limit": 5, "direction": "backward"})
    path = "/api/v1/namespaces/observability/services/http:observability-query:8080/proxy/loki/api/v1/query_range?" + params
    for attempt in range(12):
        result = kube(args, "--as=system:serviceaccount:observability:observability-reader", "get", "--raw", path)
        payload = json.loads(result.stdout)
        if payload.get("status") == "success" and payload["data"]["result"]:
            break
        if attempt == 11:
            raise ValueError("Synthetic application event not observed in Loki")
        time.sleep(5)
    summary.update({"rbacDenials": True, "routes": 200, "tlsTrustVerified": False, "lokiSyntheticEvent": True})
    (args.state_dir / f"evidence-{marker}.json").write_text(json.dumps(summary, indent=2) + "\n")
    print(json.dumps(summary))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("operation", choices=("prepare", "up", "verify", "down"))
    parser.add_argument("--state-dir", required=True, type=Path)
    parser.add_argument("--namespace", default="labctl-acceptance-homepage-iac")
    parser.add_argument("--nfs-inventory", type=Path)
    parser.add_argument("--kubeconfig", required=True, type=Path)
    parser.add_argument("--context", required=True)
    parser.add_argument("--cluster-uid", required=True)
    parser.add_argument("--ingress-ip", required=True)
    parser.add_argument("--labctl", required=True, type=Path)
    parser.add_argument("--konverter", required=True, type=Path)
    args = parser.parse_args()
    try:
        return execute(args)
    except (ValueError, OSError, KeyError, RuntimeError, subprocess.TimeoutExpired) as error:
        try:
            state = args.state_dir
            info = state.stat()
            if (
                not state.is_symlink()
                and state.is_dir()
                and info.st_uid == os.geteuid()
                and not info.st_mode & 0o077
                and state.resolve().is_relative_to(ROOT / "config")
            ):
                path = state / f"failure-{time.time_ns()}.log"
                fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                with os.fdopen(fd, "w") as log:
                    log.write(f"{type(error).__name__}: {error}\n")
                    if isinstance(error, (CommandError, subprocess.TimeoutExpired)):
                        for output in (error.stdout, error.stderr):
                            text = output.decode("utf-8", errors="replace") if isinstance(output, bytes) else output or ""
                            log.write(text + "\n")
        except OSError:
            pass
        print(f"Acceptance failed ({type(error).__name__}); preserve state and receipts.")
        return 1


def execute(args):
    args.state_dir = args.state_dir.absolute()
    if not args.state_dir.resolve().is_relative_to(ROOT / "config") or args.state_dir.is_symlink():
        raise ValueError("Use a private state directory under config/")
    for key in ("labctl", "konverter", "kubeconfig"):
        value = getattr(args, key)
        if not value.is_absolute() or not value.is_file():
            raise ValueError("Use explicit absolute tool and kubeconfig paths")
    ipaddress.ip_address(args.ingress_ip)
    target = {"context": args.context, "clusterUID": args.cluster_uid, "kubeconfig": str(args.kubeconfig), "ingressIP": args.ingress_ip}
    if args.operation == "prepare":
        if args.nfs_inventory is None:
            raise ValueError("prepare requires a metadata-only NFS inventory")
        plan = prepare(args.state_dir, args.namespace, args.nfs_inventory)
        plan["target"] = target
        (args.state_dir / "plan.json").write_text(json.dumps(plan, indent=2) + "\n")
        print("Prepared immutable synthetic workspace; no cluster calls made")
        return 0
    if args.state_dir.stat().st_mode & 0o077:
        raise ValueError("State directory must be private")
    plan = json.loads((args.state_dir / "plan.json").read_text())
    if plan["target"] != target:
        raise ValueError("Prepared target changed; preserve existing state")
    if fingerprints(args.state_dir / "workspace") != plan["workspaceHashes"]:
        raise ValueError("Staged inputs changed; preserve receipts and create a new test instead")
    uid = kube(args, "get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}").stdout
    if uid != args.cluster_uid:
        raise ValueError("Unexpected cluster UID")
    (args.state_dir / "tmp").mkdir(mode=0o700, exist_ok=True)
    if args.operation == "up":
        for stack, namespace in ((STACKS[0], plan["namespace"]), (STACKS[1], plan["webNamespace"])):
            receipt = args.state_dir / "receipts" / (stack.encode().hex() + ".json")
            if not receipt.exists() and kube(args, "get", "namespace", namespace, "--ignore-not-found", "-o", "name").stdout.strip():
                raise ValueError("Test namespace already exists; adoption is forbidden")
        seed_icon(args.state_dir, plan)
        for stack in STACKS:
            labctl(args, plan, "up", stack)
        print("Submitted both stacks through labctl; use verify to test readiness and behavior")
    elif args.operation == "down":
        existing = verify_receipts(args, allow_partial=True)
        for stack in reversed(existing):
            labctl(args, plan, "down", stack)
        print("Scaled test stacks to zero; namespace, RBAC, assets, storage and receipts retained")
    else:
        verify(args, plan)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
