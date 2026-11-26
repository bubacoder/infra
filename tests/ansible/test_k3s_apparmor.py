"""Offline tests: only temporary files and a fake AppArmor parser are used."""

# ruff: noqa: PT009, PT027

import fcntl
import fnmatch
import importlib.util
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
MODULE = ROOT / "ansible/roles/k3s_apparmor/library/k3s_apparmor_policy.py"
RUNTIME = "/var/lib/rancher/k3s/data/" + "a" * 64 + "/bin/runc"
NEW_RUNTIME = "/var/lib/rancher/k3s/data/" + "b" * 64 + "/bin/runc"
VENDOR = """# Ubuntu vendor policy
abi <abi/5.0>,
include <tunables/global>
profile runc /usr/{bin,sbin}/runc flags=(unconfined) {
  userns,
  @{exec_path} mr,
  include if exists <local/runc>
}
"""


def load_module():
    spec = importlib.util.spec_from_file_location("k3s_apparmor_policy", MODULE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class PolicyTests(unittest.TestCase):
    def setUp(self):
        previous_umask = os.umask(0o077)
        self.addCleanup(os.umask, previous_umask)
        self.policy = load_module()
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.layout = self.policy.Layout(self.root, owner=os.getuid())
        self.layout.profile.parent.mkdir(parents=True)
        self.layout.state.parent.mkdir(parents=True)
        self.layout.profile.write_text(VENDOR)
        self.layout.profile.chmod(0o644)
        self.params = {
            "state": "present",
            "vendor_sha256": self.policy.sha(VENDOR),
            "expected_loaded_sha256": self.policy.sha(VENDOR),
        }
        self.fake = FakeModule()
        self.fake.loaded_sha = self.policy.sha(VENDOR)
        self.fake.layout = self.layout
        self.real_verify_installation = self.policy.verify_installation
        self.runtime_patch = patch.object(self.policy, "verify_installation")
        self.runtime_patch.start()
        self.addCleanup(self.runtime_patch.stop)
        self.loaded_patch = patch.object(self.policy, "loaded_profile", side_effect=lambda *_: {"mode": "unconfined", "sha256": self.fake.loaded_sha})
        self.loaded_patch.start()
        self.addCleanup(self.loaded_patch.stop)

    def apply(self, **params):
        return self.policy.manage(self.fake, self.layout, {**self.params, **params})

    def receipt(self):
        return json.loads(self.layout.receipt.read_text())

    def test_present_is_idempotent_and_absent_restores_exact_source(self):
        self.assertTrue(self.apply()["changed"])
        generated = self.layout.profile.read_text()
        self.assertIn(self.policy.ATTACHMENT.lstrip("/"), generated)
        self.assertIn("usr/{bin,sbin}/runc", generated)
        self.assertIn("include if exists <local/runc>", generated)
        self.assertEqual(self.receipt()["status"], "managed")
        reloads = self.fake.reloads
        self.assertFalse(self.apply()["changed"])
        self.assertEqual(self.fake.reloads, reloads)
        self.assertTrue(self.apply(state="absent")["changed"])
        self.assertEqual(self.layout.profile.read_text(), VENDOR)
        self.assertEqual(self.receipt()["status"], "restored")
        self.assertFalse(self.apply(state="absent")["changed"])
        self.assertTrue(list(self.layout.recovery.glob("*.profile")))

    def test_check_mode_and_parser_rejection_never_write_state(self):
        self.fake.check_mode = True
        self.assertTrue(self.apply()["changed"])
        self.assertFalse(self.layout.state.exists())
        self.assertEqual(self.layout.profile.read_text(), VENDOR)
        self.assertEqual(self.fake.reloads, 0)
        self.fake.reject_parse = True
        with self.assertRaisesRegex(self.policy.PolicyError, "validation"):
            self.apply()
        self.assertFalse(self.layout.state.exists())

    def test_unknown_vendor_and_operator_edits_fail_closed(self):
        with self.assertRaisesRegex(self.policy.PolicyError, "vendor"):
            self.apply(vendor_sha256="f" * 64)
        self.apply()
        self.layout.profile.write_text(self.layout.profile.read_text() + "# operator change\n")
        with self.assertRaisesRegex(self.policy.PolicyError, "changed outside"):
            self.apply()
        with self.assertRaisesRegex(self.policy.PolicyError, "changed outside"):
            self.apply(state="absent")

    def test_unknown_initial_loaded_policy_is_not_replaced(self):
        self.fake.loaded_sha = "f" * 64
        with self.assertRaisesRegex(self.policy.PolicyError, "enrollment"):
            self.apply()
        self.assertFalse(self.layout.state.exists())
        self.assertEqual(self.fake.reloads, 0)

    def test_reload_failure_retains_pending_state_without_automatic_overwrite(self):
        self.fake.fail_next_reload = True
        with self.assertRaisesRegex(self.policy.PolicyError, "manual recovery required"):
            self.apply()
        self.assertEqual(self.layout.profile.read_text(), self.policy.candidate(VENDOR))
        self.assertEqual(self.fake.loaded_sha, self.policy.sha(VENDOR))
        self.assertEqual(self.receipt()["status"], "pending")
        self.assertEqual(self.fake.reloads, 1)
        self.assertTrue(self.apply()["changed"])

    def test_pending_recovery_rejects_unknown_loaded_hash_until_explicitly_approved(self):
        self.fake.fail_next_reload = True
        with self.assertRaises(self.policy.PolicyError):
            self.apply()
        self.fake.loaded_sha = "f" * 64
        reloads = self.fake.reloads
        with self.assertRaisesRegex(self.policy.PolicyError, "loaded policy"):
            self.apply()
        self.assertEqual(self.fake.reloads, reloads)
        self.assertTrue(self.apply(recovery_loaded_sha256="f" * 64)["changed"])

    def test_loaded_policy_drift_and_corrupt_backup_are_not_overwritten(self):
        self.apply()
        self.fake.loaded_sha = "f" * 64
        with self.assertRaisesRegex(self.policy.PolicyError, "loaded policy"):
            self.apply()
        self.fake.loaded_sha = self.receipt()["loaded_sha256"]
        backup = self.layout.recovery / (self.receipt()["original_sha256"] + ".profile")
        backup.write_text("tampered")
        with self.assertRaisesRegex(self.policy.PolicyError, "backup"):
            self.apply(state="absent")

    def test_recovery_does_not_overwrite_a_concurrent_operator_edit(self):
        self.fake.fail_next_reload = True
        self.fake.edit_on_failure = True
        with self.assertRaisesRegex(self.policy.PolicyError, "manual recovery"):
            self.apply()
        self.assertEqual(self.layout.profile.read_text(), "# operator replacement\n")
        self.assertEqual(self.receipt()["status"], "pending")
        self.assertTrue(list(self.layout.recovery.glob("*.profile")))

    def test_any_release_hash_matches_without_per_upgrade_policy_changes(self):
        self.apply()
        for path in [RUNTIME, NEW_RUNTIME]:
            self.assertTrue(fnmatch.fnmatchcase(path, self.policy.ATTACHMENT))
        self.assertFalse(self.apply()["changed"])

    def test_reviewed_vendor_upgrade_requires_rollback_before_reenrollment(self):
        self.apply()
        updated = VENDOR.replace("# Ubuntu vendor policy", "# Updated Ubuntu vendor policy")
        with self.assertRaisesRegex(self.policy.PolicyError, "vendor"):
            self.apply(vendor_sha256=self.policy.sha(updated))
        self.apply(state="absent")
        self.layout.profile.write_text(updated)
        self.fake.loaded_sha = self.policy.sha(updated)
        self.apply(vendor_sha256=self.policy.sha(updated), expected_loaded_sha256=self.policy.sha(updated))
        self.assertTrue((self.layout.recovery / (self.policy.sha(VENDOR) + ".profile")).exists())
        self.assertTrue((self.layout.recovery / (self.policy.sha(updated) + ".profile")).exists())

    def test_interrupted_transaction_resumes_only_with_the_same_plan(self):
        self.apply()
        receipt = self.receipt()
        receipt.update(status="pending", previous_sha256=self.policy.sha(VENDOR), target_state="absent")
        self.layout.receipt.write_text(json.dumps(receipt))
        with self.assertRaisesRegex(self.policy.PolicyError, "pending"):
            self.apply()
        receipt["target_state"] = "present"
        receipt["loaded_sha256"] = self.policy.sha(VENDOR)
        self.layout.receipt.write_text(json.dumps(receipt))
        self.layout.profile.write_text(VENDOR)
        self.fake.loaded_sha = self.policy.sha(VENDOR)
        self.assertTrue(self.apply()["changed"])
        self.assertEqual(self.receipt()["status"], "managed")

    def test_untrusted_paths_and_broad_patterns_are_rejected(self):
        for path in [
            "/usr/bin/runc",
            "/var/lib/rancher/k3s/data/current/bin/runc",
            "/var/lib/rancher/k3s/data/*/bin/runc",
            "/var/lib/rancher/k3s/data/" + "a" * 63 + "/bin/runc",
            "/var/lib/rancher/k3s/data/" + "a" * 65 + "/bin/runc",
            "/var/lib/rancher/k3s/data/" + "g" * 64 + "/bin/runc",
            RUNTIME.replace("/bin/", "/extra/bin/"),
            RUNTIME + "\n",
            RUNTIME.replace("/bin/", "/../bin/"),
        ]:
            with self.subTest(path=path):
                self.assertFalse(fnmatch.fnmatchcase(path, self.policy.ATTACHMENT))
        directory = self.root / "trusted"
        directory.mkdir(mode=0o700)
        executable = directory / "runc"
        executable.write_text("runtime")
        self.policy.trusted_path(executable, self.layout)
        executable.chmod(0o666)
        with self.assertRaisesRegex(self.policy.PolicyError, "writable"):
            self.policy.trusted_path(executable, self.layout)
        executable.chmod(0o600)
        link = directory / "link"
        link.symlink_to(executable)
        with self.assertRaisesRegex(self.policy.PolicyError, "symlink"):
            self.policy.trusted_path(link, self.layout)

    def test_lock_contention_does_not_change_policy(self):
        self.apply()
        with (self.layout.state / "lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaisesRegex(self.policy.PolicyError, "Another"):
                self.apply(state="absent")

    def test_existing_and_future_release_paths_require_trusted_permissions(self):
        directory = self.root / RUNTIME.lstrip("/")
        directory.parent.mkdir(mode=0o700, parents=True)
        executable = directory
        executable.write_text("synthetic-runtime")
        executable.chmod(0o700)
        self.assertEqual(self.real_verify_installation(self.layout), [str(executable)])
        new = self.root / NEW_RUNTIME.lstrip("/")
        new.parent.mkdir(mode=0o700, parents=True)
        new.write_text("new-root-installed-runtime")
        new.chmod(0o700)
        self.assertEqual(len(self.real_verify_installation(self.layout)), 2)
        new.parent.chmod(0o777)
        with self.assertRaisesRegex(self.policy.PolicyError, "writable"):
            self.real_verify_installation(self.layout)
        new.parent.chmod(0o700)
        new.unlink()
        new.symlink_to(executable)
        with self.assertRaisesRegex(self.policy.PolicyError, "symlink"):
            self.real_verify_installation(self.layout)

    def test_real_parser_accepts_the_generated_attachment_without_loading(self):
        parser = shutil.which("apparmor_parser")
        if not parser:
            self.skipTest("AppArmor parser not installed")
        result = subprocess.run(  # noqa: S603 -- fixed parser, explicitly no kernel load
            [parser, "--skip-kernel-load", "--skip-read-cache", "--Include", "/etc/apparmor.d"],
            input=self.policy.candidate(VENDOR),
            text=True,
            capture_output=True,
            check=False,
            timeout=20,
        )
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


class FakeModule:
    check_mode = False
    reject_parse = False
    fail_next_reload = False
    edit_on_failure = False
    reloads = 0

    def run_command(self, argv, **kwargs):
        if "--skip-kernel-load" in argv:
            return (1, "", "synthetic syntax failure") if self.reject_parse else (0, "", "")
        if "--replace" in argv:
            self.reloads += 1
            if self.fail_next_reload:
                self.fail_next_reload = False
                if self.edit_on_failure:
                    self.layout.profile.write_text("# operator replacement\n")
                return 1, "", "synthetic reload failure"
            self.loaded_sha = load_module().sha(self.layout.profile.read_text())
            return 0, "", ""
        raise AssertionError(f"Unexpected command: {argv}")


if __name__ == "__main__":
    unittest.main()
