"""Verify the copied services schema is a self-contained editor entry point."""

# ruff: noqa: PT009 -- unittest assertions give consistent failure diagnostics

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class ServicesSchemaTests(unittest.TestCase):
    def test_all_references_are_local_and_resolve(self):
        schema = yaml.safe_load((ROOT / "config-example/profiles/services-schema.yaml").read_text())

        def walk(value):
            if isinstance(value, dict):
                for key, child in value.items():
                    if key == "$ref":
                        self.assertTrue(child.startswith("#/"), child)
                        target = schema
                        for part in child[2:].split("/"):
                            target = target[part.replace("~1", "/").replace("~0", "~")]
                        self.assertIsInstance(target, dict)
                    else:
                        walk(child)
            elif isinstance(value, list):
                for child in value:
                    walk(child)

        walk(schema)
        definitions = schema["definitions"]
        self.assertEqual(definitions["compose"]["properties"]["backend"]["enum"], ["compose"])
        self.assertEqual(definitions["kubernetes"]["properties"]["backend"]["const"], "kubernetes")
        self.assertIn("kubernetes", definitions["kubernetes"]["properties"])


if __name__ == "__main__":
    unittest.main()
