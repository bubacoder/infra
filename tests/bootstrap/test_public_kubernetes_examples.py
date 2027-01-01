"""Public Kubernetes profile examples stay self-contained or explicitly non-renderable."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
PROFILE = ROOT / "config-example/profiles/kubernetes"


class KubernetesExampleTests(unittest.TestCase):
    def test_offline_profile_references_only_tracked_converter_inputs(self):
        profile = yaml.safe_load((PROFILE / "offline.yaml").read_text())
        references = [profile["defaults"]["converterConfig"]]
        references.extend(
            entry[next(iter(entry))]["converterConfig"] for entry in profile["services"] if "converterConfig" in entry[next(iter(entry))]
        )
        for reference in references:
            self.assertTrue((PROFILE / reference).is_file(), reference)

    def test_catalog_profile_is_marked_non_renderable(self):
        readme = (PROFILE / "README.md").read_text()
        self.assertIn("not a renderable profile", readme)
        self.assertIn("offline.yaml", readme)
        services = yaml.safe_load((PROFILE / "services.yaml").read_text())
        self.assertEqual(services["backend"], "kubernetes")


if __name__ == "__main__":
    unittest.main()
