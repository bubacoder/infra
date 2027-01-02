"""Container execution for backup exports; Docker by default, Kubernetes opt-in."""

import json
import os
import shutil
import socket
import subprocess
import time
from contextlib import contextmanager
from contextvars import ContextVar
from pathlib import Path

from .common import BackupError


class DockerRuntime:
    """Preserve the existing Docker CLI behavior."""

    kind = "docker"

    def exec_argv(self, container: str, command: list[str], *, user: str | None = None, interactive: bool = False) -> list[str]:
        argv = ["docker", "exec"]
        if interactive:
            argv.append("--interactive")
        if user:
            argv.extend(["--user", user])
        return [*argv, container, *command]

    def capture(self, container: str, command: list[str], *, user: str | None = None, timeout: int = 120) -> str:
        return run_capture(self.exec_argv(container, command, user=user), timeout)

    def is_running(self, container: str, *, writer: bool = False) -> bool:
        docker = shutil.which("docker")
        if docker is None:
            raise BackupError("Docker executable not found")
        try:
            result = subprocess.run(  # noqa: S603
                [docker, "inspect", "--format", "{{.State.Running}}", container],
                capture_output=True,
                text=True,
                check=True,
                timeout=30,
            )
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            raise BackupError(f"Cannot inspect container {container}") from error
        return result.stdout.strip() == "true"

    def lifecycle_argv(self, action: str, container: str, *, writer: bool = False) -> list[str]:
        if action == "stop":
            return ["docker", "stop", "--time", "30", container]
        if action == "start":
            return ["docker", "start", container]
        raise BackupError("Unknown container lifecycle action")

    def wait_running(self, container: str, *, writer: bool = False) -> None:
        return

    @contextmanager
    def tunnel(self, _container: str, _remote_port: int):
        raise BackupError("Port forwarding is only available for the Kubernetes runtime")
        yield  # pragma: no cover


class KubernetesRuntime:
    """Execute in one explicitly selected labctl-managed workload."""

    kind = "kubernetes"

    def __init__(self, spec: dict, kubeconfig: str, context: str) -> None:
        if not isinstance(spec, dict) or set(spec) - {"namespace", "workload", "container", "writer"}:
            raise BackupError("Invalid Kubernetes backup runtime configuration")
        if not isinstance(kubeconfig, str) or not Path(kubeconfig).is_absolute() or not Path(kubeconfig).is_file():
            raise BackupError("Kubernetes backups require an existing absolute kubeconfig")
        if not isinstance(context, str) or not context:
            raise BackupError("Kubernetes backups require an explicit context")
        self.spec = spec
        self.kubeconfig = kubeconfig
        self.context = context
        self.writer_replicas: int | None = None
        self._validate_workload({key: spec[key] for key in ("namespace", "workload", "container")}, "runtime")
        if "writer" in spec:
            self._validate_workload(spec["writer"], "writer")

    @staticmethod
    def _validate_workload(spec: object, label: str) -> None:
        if not isinstance(spec, dict) or set(spec) != {"namespace", "workload", "container"}:
            raise BackupError(f"Kubernetes backup {label} requires namespace, workload and container")
        for field in ("namespace", "workload", "container"):
            value = spec[field]
            if not isinstance(value, str) or not value or len(value) > 63 or any(c not in "abcdefghijklmnopqrstuvwxyz0123456789-" for c in value):
                raise BackupError(f"Invalid Kubernetes backup {label} {field}")

    def _kubectl(self) -> list[str]:
        executable = shutil.which("kubectl")
        if executable is None:
            # K3s installs kubectl beside its own binary, outside cron's PATH.
            candidate = Path("/usr/local/bin/kubectl")
            if candidate.is_file() and os.access(candidate, os.X_OK):
                executable = str(candidate)
        if executable is None:
            raise BackupError("kubectl executable not found")
        return [executable, "--kubeconfig", self.kubeconfig, "--context", self.context]

    @staticmethod
    def _run(argv: list[str], *, timeout: int = 30) -> subprocess.CompletedProcess:
        try:
            return subprocess.run(argv, capture_output=True, text=True, check=True, timeout=timeout)  # noqa: S603
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
            raise BackupError(f"Kubernetes backup operation failed: {argv[0]} {argv[1] if len(argv) > 1 else ''}") from error

    def _pod(self, workload: dict) -> str:
        result = self._run(
            [
                *self._kubectl(),
                "get",
                "pods",
                "--namespace",
                workload["namespace"],
                "--selector",
                f"app.kubernetes.io/instance={workload['workload']}",
                "-o",
                "json",
            ]
        )
        try:
            pods = json.loads(result.stdout)["items"]
        except (ValueError, KeyError, TypeError) as error:
            raise BackupError("Cannot inspect Kubernetes backup pod") from error
        ready = []
        for pod in pods:
            if pod.get("metadata", {}).get("deletionTimestamp"):
                continue
            if pod.get("status", {}).get("phase") != "Running":
                continue
            statuses = pod.get("status", {}).get("containerStatuses", [])
            if any(status.get("name") == workload["container"] and status.get("ready") for status in statuses):
                ready.append(pod["metadata"]["name"])
        if len(ready) != 1:
            raise BackupError(f"Expected exactly one ready pod for {workload['workload']}")
        return ready[0]

    def exec_argv(self, _container: str, command: list[str], *, user: str | None = None, interactive: bool = False) -> list[str]:
        spec = self.spec
        argv = [*self._kubectl(), "exec", "--namespace", spec["namespace"]]
        if interactive:
            argv.append("--stdin")
        argv.extend([self._pod(spec), "--container", spec["container"], "--"])
        if user:
            argv.extend(["gosu", user])
        return [*argv, *command]

    def capture(self, container: str, command: list[str], *, user: str | None = None, timeout: int = 120) -> str:
        return run_capture(self.exec_argv(container, command, user=user), timeout)

    def is_running(self, _container: str, *, writer: bool = False) -> bool:
        if not writer:
            self._pod(self.spec)
            return True
        if "writer" not in self.spec:
            raise BackupError("Kubernetes writer runtime is not configured")
        replicas, _ready = self._writer_status()
        if replicas > 0:
            self.writer_replicas = replicas
        return replicas > 0

    def _writer_status(self) -> tuple[int, int]:
        writer_spec = self.spec["writer"]
        result = self._run([*self._kubectl(), "get", "deployment", writer_spec["workload"], "--namespace", writer_spec["namespace"], "-o", "json"])
        try:
            deployment = json.loads(result.stdout)
            return int(deployment["spec"].get("replicas", 1)), int(deployment.get("status", {}).get("readyReplicas", 0))
        except (ValueError, KeyError, TypeError) as error:
            raise BackupError("Cannot inspect Kubernetes writer") from error

    def lifecycle_argv(self, action: str, _container: str, *, writer: bool = False) -> list[str]:
        if not writer or "writer" not in self.spec:
            raise BackupError("Kubernetes lifecycle requires the configured writer")
        writer_spec = self.spec["writer"]
        if action == "stop":
            replicas = 0
        elif action == "start":
            replicas = self.writer_replicas if self.writer_replicas is not None and self.writer_replicas > 0 else 1
        else:
            raise BackupError("Unknown container lifecycle action")
        return [
            *self._kubectl(),
            "scale",
            "deployment",
            writer_spec["workload"],
            "--namespace",
            writer_spec["namespace"],
            f"--replicas={replicas}",
        ]

    def wait_running(self, _container: str, *, writer: bool = False) -> None:
        if not writer or "writer" not in self.spec:
            return
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            if self._writer_status()[1] > 0:
                return
            time.sleep(2)
        raise BackupError("Kubernetes writer did not become ready")

    @contextmanager
    def tunnel(self, _container: str, remote_port: int):
        """Forward a loopback-only ephemeral port to the selected Pod."""
        spec = self.spec
        pod = self._pod(spec)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            local_port = listener.getsockname()[1]
        process = subprocess.Popen(  # noqa: S603 -- fixed kubectl, no shell
            [
                *self._kubectl(),
                "port-forward",
                "--namespace",
                spec["namespace"],
                pod,
                f"{local_port}:{remote_port}",
            ],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        try:
            deadline = time.monotonic() + 30
            while True:
                if process.poll() is not None:
                    raise BackupError("Kubernetes port-forward exited before becoming ready")
                try:
                    with socket.create_connection(("127.0.0.1", local_port), timeout=1):
                        break
                except OSError:
                    if time.monotonic() >= deadline:
                        raise BackupError("Kubernetes port-forward did not become ready") from None
                    time.sleep(0.2)
            yield f"http://127.0.0.1:{local_port}"
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()


_runtime: ContextVar[DockerRuntime | KubernetesRuntime | None] = ContextVar("backup_runtime", default=None)


def current_runtime() -> DockerRuntime | KubernetesRuntime:
    return _runtime.get() or DockerRuntime()


@contextmanager
def use_runtime(runtime: DockerRuntime | KubernetesRuntime):
    token = _runtime.set(runtime)
    try:
        yield
    finally:
        _runtime.reset(token)


def run_capture(argv: list[str], timeout: int) -> str:
    executable = shutil.which(argv[0])
    if executable is None:
        raise BackupError(f"Container runtime executable not found: {argv[0]}")
    try:
        result = subprocess.run([executable, *argv[1:]], capture_output=True, text=True, check=True, timeout=timeout)  # noqa: S603
    except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
        raise BackupError(f"Container runtime command failed: {argv[0]}") from error
    return result.stdout


def build_runtime(name: str, target: dict, kubeconfig: str | None, context: str | None) -> DockerRuntime | KubernetesRuntime:
    if name == "docker":
        return DockerRuntime()
    if name != "kubernetes":
        raise BackupError("Unknown backup runtime")
    engine = target.get("engine")
    if engine == "sqlite":
        # SQLite exports read the mounted application tree directly and never
        # invoke a container runtime. Missing host paths fail in the exporter.
        return DockerRuntime()
    if engine not in {"postgresql", "mongodb", "couchdb", "qdrant", "homeassistant"}:
        raise BackupError(f"Kubernetes backup runtime is not implemented for {engine}")
    if "kubernetes" not in target:
        raise BackupError("No Kubernetes runtime settings for this backup target")
    return KubernetesRuntime(target["kubernetes"], kubeconfig, context)
