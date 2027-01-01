"""Install the host gate into a disposable tree, without service management."""

# ruff: noqa: PT009, PT027 -- unittest assertions
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("ansible-playbook"), "Ansible is not installed")
class StorageInstallerTests(unittest.TestCase):
    def test_install_reapply_and_refusal(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory())).resolve()
        base = root / "ansible/playbooks"
        (base / "templates").mkdir(parents=True)
        template = "templates/infra-postgresql-storage.service.j2"
        shutil.copyfile(ROOT / "ansible/playbooks" / template, base / template)
        (root / "scripts").mkdir()
        for name in ("check_local_storage.py", "publish_postgresql_storage.py"):
            shutil.copyfile(ROOT / "scripts" / name, root / "scripts" / name)
        source = (ROOT / "ansible/playbooks/k3s-postgresql-storage.yaml").read_text()
        source = source.replace("owner: root", f"owner: '{os.getuid()}'").replace("group: root", f"group: '{os.getgid()}'")
        play = yaml.safe_load(source.replace("uid == 0", f"uid == {os.getuid()}"))[0]
        play["become"] = False
        self.assertIn("ansible.builtin.systemd_service", play["tasks"].pop())
        unit = root / "infra-postgresql-storage.service"
        helper = root / "bin/publish_postgresql_storage.py"
        play["vars"].update(
            pg_gate_dir=str(helper.parent),
            pg_gate_unit=str(unit),
            k3s_postgresql_storage_acknowledged=True,
            k3s_pg_parent=str(root / "absent"),
            k3s_pg_mountpoint=str(root),
            k3s_pg_fsroot="/",
            k3s_pg_uuid="00000000-0000-0000-0000-000000000001",
            k3s_pg_fstype="ext4",
            k3s_pg_gid=999,
        )
        inventory = root / "inventory"
        inventory.write_text("[k3s_existing_hosts]\nlocalhost ansible_connection=local\n")

        def run(*extra):
            file = base / "gate.yaml"
            file.write_text(yaml.safe_dump([play]))
            return subprocess.run(  # noqa: S603 -- disposable local play
                [shutil.which("ansible-playbook"), "-i", str(inventory), str(file), *extra],
                cwd=root,
                capture_output=True,
                text=True,
                timeout=90,
                check=False,
            )

        self.assertNotEqual(run("-e", "k3s_pg_uuid=" + "-" * 36).returncode, 0)
        self.assertFalse(helper.parent.exists())
        first = run()
        self.assertEqual(first.returncode, 0, first.stdout)
        second = run()
        self.assertEqual(second.returncode, 0, second.stdout)
        self.assertIn("changed=0", second.stdout)
        command = next(line.removeprefix("ExecStart=") for line in unit.read_text().splitlines() if line.startswith("ExecStart="))
        self.assertIn(str(helper), command)
        self.assertIn(str(root / "absent/18/docker"), command)
        refused = subprocess.run(command.split(), capture_output=True, text=True, check=False)  # noqa: S603 -- rendered fixture
        self.assertIn("publication refused", refused.stderr)
        self.assertFalse((root / "absent").exists())
        for target in (helper, unit):
            original = target.read_bytes()
            target.write_bytes(b"foreign")
            self.assertNotEqual(run().returncode, 0)
            self.assertEqual(target.read_bytes(), b"foreign")
            target.write_bytes(original)
        helper.chmod(0o666)
        self.assertNotEqual(run().returncode, 0)
        self.assertEqual(helper.stat().st_mode & 0o777, 0o666)
