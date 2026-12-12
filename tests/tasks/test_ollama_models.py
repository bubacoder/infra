"""Offline tests for the Ollama HTTP model helper."""

# ruff: noqa: PT009, PT027, SIM117 -- unittest assertions and context managers
import importlib.util
import io
import json
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location("ollama_models", ROOT / "scripts/ollama-models.py")
OLLAMA_MODELS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(OLLAMA_MODELS)


class OllamaModelsTests(unittest.TestCase):
    def test_pull_posts_model_and_streams_progress(self):
        response = io.BytesIO(b'{"status":"pulling manifest"}\n{"status":"downloading","total":100,"completed":50}\n{"status":"success"}\n')
        with patch.object(OLLAMA_MODELS, "urlopen", return_value=response) as urlopen:
            OLLAMA_MODELS.pull_model("https://ollama.example.invalid", "qwen3:8b")

        request = urlopen.call_args.args[0]
        self.assertEqual(request.full_url, "https://ollama.example.invalid/api/pull")
        self.assertEqual(json.loads(request.data), {"model": "qwen3:8b", "stream": True})

    def test_pull_fails_on_api_error(self):
        with patch.object(OLLAMA_MODELS, "urlopen", return_value=io.BytesIO(b'{"error":"synthetic"}\n')):
            with self.assertRaisesRegex(RuntimeError, "synthetic"):
                OLLAMA_MODELS.pull_model("https://ollama.example.invalid", "qwen3:8b")

    def test_list_models_reads_tags(self):
        response = io.BytesIO(json.dumps({"models": [{"name": "qwen3:8b"}]}).encode())
        with patch.object(OLLAMA_MODELS, "urlopen", return_value=response) as urlopen:
            with patch("sys.stdout", new_callable=io.StringIO) as stdout:
                OLLAMA_MODELS.list_models("https://ollama.example.invalid")

        self.assertEqual(urlopen.call_args.args[0].full_url, "https://ollama.example.invalid/api/tags")
        self.assertIn("qwen3:8b", stdout.getvalue())

    def test_api_url_requires_https_origin(self):
        for value in ("http://ollama.example.invalid", "https://user@ollama.example.invalid/path"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                OLLAMA_MODELS.api_url(value, "/api/pull")


if __name__ == "__main__":
    unittest.main()
