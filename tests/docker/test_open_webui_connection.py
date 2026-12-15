"""Offline contract for Open WebUI's explicit caller-owned Ollama grant."""

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class OpenWebUIConnectionTests(unittest.TestCase):
    def test_healthcheck_matches_image_health_endpoint(self):
        project = yaml.safe_load((ROOT / "docker/ai/open-webui/open-webui.yaml").read_text())
        health = project["services"]["open-webui"]["healthcheck"]
        if health["test"] != [
            "CMD-SHELL",
            "curl --silent --fail http://127.0.0.1:8080/health | jq -ne 'input.status == true'",
        ]:
            self.fail("Use the image's normal health endpoint")

    def test_supported_ollama_base_url_keeps_the_docker_route_selectable(self):
        project = yaml.safe_load((ROOT / "docker/ai/open-webui/open-webui.yaml").read_text())
        environment = project["services"]["open-webui"]["environment"]
        if "OLLAMA_API_BASE_URL" in environment:
            self.fail("Do not use the deprecated Ollama endpoint variable")
        if environment.get("OLLAMA_BASE_URL") != "${OPEN_WEBUI_OLLAMA_BASE_URL:-https://ollama.${MYDOMAIN}}":
            self.fail("Keep the declared Docker HTTPS route without /api and allow explicit Kubernetes selection")

    def test_ollama_connection_is_limited_to_the_exact_service_and_tcp_port(self):
        project = yaml.safe_load((ROOT / "docker/ai/open-webui/open-webui.yaml").read_text())
        connections = project["services"]["open-webui"]["x-kubernetes"]["connections"]
        if connections != {"ollama": {"service": "ollama/ollama", "ports": "11434/tcp"}}:
            self.fail("Grant only Open WebUI to the explicit Ollama workload on TCP 11434")


if __name__ == "__main__":
    unittest.main()
