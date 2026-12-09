"""Regression checks for documentation publishing configuration and source links."""

# ruff: noqa: PT009 -- unittest assertions remain active with optimized Python

import importlib.util
import logging
import unittest
from pathlib import Path

import yaml

REPOSITORY = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("docs_link_processor", REPOSITORY / "docs/web/link_processor.py")
link_processor = importlib.util.module_from_spec(SPEC)
if SPEC.loader is None:
    raise RuntimeError("Cannot load docs/web/link_processor.py")
SPEC.loader.exec_module(link_processor)


class DocsSiteTests(unittest.TestCase):
    def setUp(self) -> None:
        self.config = yaml.safe_load((REPOSITORY / "docs/web/update-docs-config.yaml").read_text())

    def test_documentation_targets_are_unique(self) -> None:
        targets = {}
        for source, target, _weight in self.config["locations"]:
            if source.endswith("/"):
                entries = [
                    (str(path), Path(target) / ("_index.md" if path.name == "README.md" else path.name))
                    for path in (REPOSITORY / source).iterdir()
                    if path.suffix == ".md"
                ]
            else:
                entries = [(source, Path(target))]
            for origin, destination in entries:
                with self.subTest(destination=str(destination)):
                    if destination in targets:
                        self.fail(f"{origin} would overwrite {targets[destination]}")
                targets[destination] = origin

    def test_backup_relative_links_exist(self) -> None:
        source = REPOSITORY / "docs/backup.md"
        processor = link_processor.LinkProcessor(
            logging.getLogger(__name__),
            self.config["locations"],
            REPOSITORY,
            REPOSITORY / "docs/web/src/content",
            self.config["repository_url"],
        )
        for text, url in processor.extract_relative_links(source.read_text()):
            with self.subTest(text=text, url=url):
                if not processor.is_valid_link(source, url):
                    self.fail(f"Missing backup documentation target: {url}")

    def test_service_guide_is_published_and_links_exist(self) -> None:
        source = REPOSITORY / "docs/services-configuration.md"
        self.assertIn("docs/services-configuration.md", [item[0] for item in self.config["locations"]])
        processor = link_processor.LinkProcessor(
            logging.getLogger(__name__),
            self.config["locations"],
            REPOSITORY,
            REPOSITORY / "docs/web/src/content",
            self.config["repository_url"],
        )
        for text, url in processor.extract_relative_links(source.read_text()):
            with self.subTest(text=text, url=url):
                if not processor.is_valid_link(source, url):
                    self.fail(f"Missing service documentation target: {url}")

    def test_operator_guides_are_published_and_links_exist(self) -> None:
        published_sources = {item[0] for item in self.config["locations"]}
        expected = {
            "docs/bootstrap-aws.md",
            "docs/bootstrap-dns.md",
            "docs/authentik-kubernetes.md",
            "docs/labctl-design.md",
            "kubernetes/README.md",
            "docker/core/authentik/app-onboarding.md",
        }
        self.assertTrue(expected.issubset(published_sources), expected - published_sources)

        processor = link_processor.LinkProcessor(
            logging.getLogger(__name__),
            self.config["locations"],
            REPOSITORY,
            REPOSITORY / "docs/web/src/content",
            self.config["repository_url"],
        )
        for relative in expected:
            source = REPOSITORY / relative
            for text, url in processor.extract_relative_links(source.read_text()):
                with self.subTest(source=relative, text=text, url=url):
                    if not processor.is_valid_link(source, url):
                        self.fail(f"Missing operator documentation target: {url}")


if __name__ == "__main__":
    unittest.main()
