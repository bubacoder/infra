"""Offline safety checks for the cluster relay PoC fixture."""

# ruff: noqa: PT009, PT027 -- unittest test suite

import copy
import unittest

from scripts.observability.relay_synthetic import fixture


class RelaySyntheticFixtureTests(unittest.TestCase):
    def setUp(self):
        self.relay = {
            "name": "relay-helper",
            "image": "example.invalid/relay@sha256:" + "a" * 64,
            "volumeMounts": [
                {"name": "source", "mountPath": "/relay-source-0", "readOnly": True},
                {"name": "state", "mountPath": "/relay-state"},
                {"name": "config", "mountPath": "/relay-config", "readOnly": True},
            ],
        }
        self.objects = [
            {"kind": "ConfigMap", "metadata": {"name": "config", "namespace": "synthetic", "labels": {}}, "data": {"fluent-bit.conf": "test"}},
            {
                "kind": "Deployment",
                "spec": {
                    "template": {
                        "spec": {
                            "containers": [{"name": "app"}, self.relay],
                            "volumes": [
                                {"name": "source", "persistentVolumeClaim": {"claimName": "app-logs"}},
                                {"name": "state", "emptyDir": {"sizeLimit": "16Mi"}},
                                {"name": "config", "configMap": {"name": "config"}},
                            ],
                        }
                    }
                },
            },
        ]

    def test_isolated_pod_uses_unmodified_helper_and_disposable_source(self):
        original_relay = copy.deepcopy(self.relay)
        config, policy, pod, container = fixture(self.objects, "synthetic", "owner", "marker")
        self.assertEqual(pod["spec"]["containers"][1], original_relay)
        self.assertEqual(container, original_relay["name"])
        self.assertFalse(pod["spec"]["automountServiceAccountToken"])
        self.assertEqual(policy["spec"]["egress"], [])
        self.assertEqual(next(v for v in pod["spec"]["volumes"] if v["name"] == "source")["emptyDir"]["sizeLimit"], "16Mi")
        self.assertEqual(config["metadata"]["labels"]["infra.observability/test-owner"], "owner")

    def test_refuses_wrong_namespace(self):
        with self.assertRaisesRegex(ValueError, "namespace"):
            fixture(self.objects, "wrong", "owner", "marker")
