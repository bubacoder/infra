"""Offline tests for Docker-default and profile-selected Ollama model tasks."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class OfflineOllamaTaskTests(unittest.TestCase):
    def run_task(self, task="ollama", *, profile=None, valid_profile=True):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        (root / "scripts").mkdir()
        (root / "bin").mkdir()
        for name in ("localhost", "kubernetes"):
            profile_dir = root / "config/profiles" / name
            profile_dir.mkdir(parents=True)
            (profile_dir / "services.yaml").write_text("version: 1\nservices: []\n")
        shutil.copyfile(ROOT / "Taskfile.offline.yaml", root / "Taskfile.yaml")

        labctl = root / "scripts/labctl"
        labctl.write_text(
            """#!/bin/sh
set -eu
printf '%s\\n' "$1 $2" >> "$LABCTL_CALLS"
if [ "$1" = config ] && [ "$2" = exec ]; then
    [ "$VALID_PROFILE" = true ]
    shift 2
    profile=
    while [ "$#" -gt 0 ] && [ "$1" != -- ]; do
        if [ "$1" = --profile ]; then profile=$2; shift 2; else shift; fi
    done
    [ -f "config/profiles/$profile/services.yaml" ] || { echo "missing services.yaml" >&2; exit 1; }
    printf 'profile=%s\\n' "$profile" >> "$LABCTL_CALLS"
    shift
    export MYDOMAIN=example.invalid
    exec "$@"
fi
echo "unexpected labctl command" >&2
exit 2
"""
        )
        labctl.chmod(0o755)

        kiwix = root / "scripts/get-offline-data-kiwix.sh"
        kiwix.write_text('#!/bin/sh\nprintf "kiwix\\n" >> "$HOST_TASKS"\n')
        kiwix.chmod(0o755)

        docker = root / "bin/docker"
        docker.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> "$DOCKER_CALLS"\n[ "$1" != ps ] || printf "container-id\\n"\n')
        docker.chmod(0o755)

        python = root / "bin/python3"
        python.write_text('#!/bin/sh\nprintf "%s\\n" "$*" > "$PYTHON_CALL"\n')
        python.chmod(0o755)
        for executable in ("rsync", "ssh"):
            stub = root / "bin" / executable
            stub.write_text(f'#!/bin/sh\nprintf "{executable} %s\\n" "$*" >> "$HOST_TASKS"\n')
            stub.chmod(0o755)

        labctl_calls = root / "labctl-calls"
        docker_calls = root / "docker-calls"
        python_call = root / "python-call"
        host_tasks = root / "host-tasks"
        env = dict(
            os.environ,
            PATH=f"{root / 'bin'}:{os.environ['PATH']}",
            LABCTL_CALLS=str(labctl_calls),
            DOCKER_CALLS=str(docker_calls),
            PYTHON_CALL=str(python_call),
            HOST_TASKS=str(host_tasks),
            VALID_PROFILE=str(valid_profile).lower(),
        )
        env.pop("MYDOMAIN", None)
        args = [shutil.which("task"), "--taskfile", "Taskfile.yaml", task]
        if profile is not None:
            args.append(f"PROFILE={profile}")
        result = subprocess.run(args, cwd=root, env=env, capture_output=True, text=True, check=False, timeout=30)
        return result, labctl_calls, docker_calls, python_call, host_tasks

    def test_default_uses_localhost_api(self):
        result, labctl_calls, docker_calls, python_call, _ = self.run_task()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(docker_calls.exists())
        self.assertIn("profile=localhost", labctl_calls.read_text())
        self.assertIn("scripts/ollama-models.py https://ollama.example.invalid", python_call.read_text())
        self.assertIn("qwen3.5:2b qwen3:8b nomic-embed-text", python_call.read_text())

    def test_kubernetes_profile_uses_api_helper(self):
        result, labctl_calls, docker_calls, python_call, _ = self.run_task(profile="kubernetes")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(docker_calls.exists())
        calls = labctl_calls.read_text().splitlines()
        self.assertEqual(calls, ["config exec", "profile=kubernetes"])
        invocation = python_call.read_text()
        self.assertIn("scripts/ollama-models.py https://ollama.example.invalid", invocation)
        self.assertIn("qwen3.5:2b qwen3:8b nomic-embed-text", invocation)

    def test_invalid_kubernetes_profile_fails_before_api_call(self):
        result, labctl_calls, docker_calls, python_call, _ = self.run_task(profile="kubernetes", valid_profile=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len(labctl_calls.read_text().splitlines()), 1)
        self.assertFalse(docker_calls.exists())
        self.assertFalse(python_call.exists())

    def test_aggregate_keeps_docker_host_and_proxmox_defaults(self):
        result, labctl_calls, docker_calls, python_call, host_tasks = self.run_task("all", profile="kubernetes")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(python_call.exists())
        self.assertFalse(docker_calls.exists())
        self.assertEqual(labctl_calls.read_text().splitlines(), ["config exec", "profile=localhost"] * 2)
        tasks = host_tasks.read_text()
        self.assertIn("kiwix", tasks)
        self.assertIn("rsync ", tasks)
        self.assertIn("ssh ", tasks)


if __name__ == "__main__":
    unittest.main()
