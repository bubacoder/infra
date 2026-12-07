"""Local validation tests for authentik-apps.py."""

# ruff: noqa: PT009, PT027 -- unittest-style fixtures
import importlib.util
import os
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

MODULE_PATH = Path(__file__).resolve().parents[2] / "scripts/authentik-apps.py"
SPEC = importlib.util.spec_from_file_location("authentik_apps", MODULE_PATH)
authentik_apps = importlib.util.module_from_spec(SPEC)
if SPEC.loader is None:
    raise RuntimeError("Cannot load authentik-apps.py")
SPEC.loader.exec_module(authentik_apps)


class ManifestTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tempdir = tempfile.TemporaryDirectory()
        self.host = Path(self.tempdir.name)
        self.manifest = self.host / "apps.yaml"
        self.manifest.write_text("""version: 1
authentik:
  url: "${AUTHENTIK_URL}"
  token_file: authentik/api-token
  outpost: authentik Embedded Outpost
applications:
  - name: Grafana
    slug: grafana
    launch_url: "https://grafana.${MYDOMAIN}/"
    group: monitoring
    provider:
      type: oidc
      name: Grafana
      client_id: "${CLIENT_ID}"
      client_secret_file: grafana/secret
      redirect_uris: ["https://grafana.${MYDOMAIN}/login/generic_oauth"]
""")
        self.env = {"AUTHENTIK_URL": "https://sso.example.test", "MYDOMAIN": "example.test", "CLIENT_ID": "grafana"}

    def tearDown(self) -> None:
        self.tempdir.cleanup()

    def test_valid_manifest_needs_no_network(self) -> None:
        loaded = authentik_apps.load_manifest(self.manifest, self.env, self.host)
        if loaded["authentik"]["url"] != "https://sso.example.test":
            self.fail("Auth URL was not expanded")
        if loaded["applications"][0]["provider"]["scope_mappings"] != list(authentik_apps.OIDC_MAPPINGS):
            self.fail("Default OIDC scope mappings were not applied")

    def test_rejects_duplicate_oidc_scope_mappings(self) -> None:
        self.manifest.write_text(
            self.manifest.read_text().replace(
                'redirect_uris: ["https://grafana.${MYDOMAIN}/login/generic_oauth"]',
                'redirect_uris: ["https://grafana.${MYDOMAIN}/login/generic_oauth"]\n      scope_mappings: [duplicate, duplicate]',
            )
        )
        try:
            authentik_apps.load_manifest(self.manifest, self.env, self.host)
        except authentik_apps.ConfigError:
            return
        self.fail("Duplicate OIDC scope mappings were accepted")

    def test_loads_oidc_signing_key(self) -> None:
        self.manifest.write_text(
            self.manifest.read_text().replace(
                'redirect_uris: ["https://grafana.${MYDOMAIN}/login/generic_oauth"]',
                'redirect_uris: ["https://grafana.${MYDOMAIN}/login/generic_oauth"]\n      signing_key: "${SIGNING_KEY}"',
            )
        )
        loaded = authentik_apps.load_manifest(self.manifest, dict(self.env, SIGNING_KEY="signing-key-id"), self.host)
        if loaded["applications"][0]["provider"].get("signing_key") != "signing-key-id":
            self.fail("OIDC signing key was not loaded")

    def test_loads_public_implicit_client_without_secret(self) -> None:
        self.manifest.write_text(
            self.manifest.read_text().replace(
                "      client_secret_file: grafana/secret\n",
                "      client_type: public\n      grant_types: [implicit]\n",
            )
        )
        loaded = authentik_apps.load_manifest(self.manifest, self.env, self.host)
        provider = loaded["applications"][0]["provider"]
        if provider["client_type"] != "public" or provider["grant_types"] != ["implicit"]:
            self.fail("Public implicit client was not loaded")

    def test_expands_nested_environment_values(self) -> None:
        env = dict(self.env, AUTHENTIK_URL="https://sso.${MYDOMAIN}")
        loaded = authentik_apps.load_manifest(self.manifest, env, self.host)
        if loaded["authentik"]["url"] != "https://sso.example.test":
            self.fail("Nested Authentik URL was not expanded")

    def test_rejects_non_https_authentik_url(self) -> None:
        env = dict(self.env, AUTHENTIK_URL="http://sso.example.test")
        try:
            authentik_apps.load_manifest(self.manifest, env, self.host)
        except authentik_apps.ConfigError:
            return
        self.fail("Non-HTTPS Authentik URL was accepted")

    def test_rejects_missing_expansion(self) -> None:
        try:
            authentik_apps.load_manifest(self.manifest, {"AUTHENTIK_URL": "https://sso.example.test"}, self.host)
        except authentik_apps.ConfigError:
            return
        self.fail("Missing manifest variable was accepted")

    def test_rejects_unsafe_secret_path(self) -> None:
        self.manifest.write_text(self.manifest.read_text().replace("grafana/secret", "../secret"))
        try:
            authentik_apps.load_manifest(self.manifest, self.env, self.host)
        except authentik_apps.ConfigError:
            return
        self.fail("Unsafe secret path was accepted")

    def test_application_lookup_uses_slug_endpoint(self) -> None:
        class Client:
            def request(self, method: str, path: str) -> dict:
                if (method, path) != ("GET", "core/applications/grafana/"):
                    raise RuntimeError("Unexpected request")
                return {"slug": "grafana"}

        application = authentik_apps.application_by_slug(Client(), "grafana")
        if application != {"slug": "grafana"}:
            self.fail("Application was not resolved by slug")

    def test_existing_scope_mappings_do_not_update_for_order_only(self) -> None:
        app = {
            "provider": {
                "type": "oidc",
                "name": "Grafana",
                "scope_mappings": ["first", "second"],
                "reconcile_scope_mappings": True,
            }
        }

        class Client:
            def list(self, path):
                if path == "providers/oauth2/":
                    return [{"name": "Grafana", "pk": 1, "property_mappings": ["b", "a"]}]
                if path == "propertymappings/provider/scope/":
                    return [{"managed": "first", "pk": "a"}, {"managed": "second", "pk": "b"}]
                raise AssertionError("unexpected endpoint")

            def request(self, *_args, **_kwargs):
                raise AssertionError("order-only difference must not cause an update")

        if authentik_apps.ensure_provider(Client(), app)["pk"] != 1:
            self.fail("existing provider was not returned")

    def test_lists_all_api_pages(self) -> None:
        client = object.__new__(authentik_apps.AuthentikClient)
        requests: list[tuple[str, str, dict[str, int]]] = []

        def request(method: str, path: str, **kwargs: object) -> dict:
            params = kwargs.get("params", {})
            requests.append((method, path, params))
            return (
                {"pagination": {"next": 2}, "results": [{"name": "first"}]}
                if not params
                else {"pagination": {"next": 0}, "results": [{"name": "second"}]}
            )

        client.request = request
        if client.list("core/groups/") != [{"name": "first"}, {"name": "second"}]:
            self.fail("Later API page was not returned")
        if requests != [("GET", "core/groups/", {}), ("GET", "core/groups/", {"page": 2})]:
            self.fail("API pages were not requested in order")

    def test_selects_one_declared_application(self) -> None:
        loaded = authentik_apps.load_manifest(self.manifest, self.env, self.host)
        selected = authentik_apps.select_application(loaded, "grafana")
        if [app["slug"] for app in selected["applications"]] != ["grafana"]:
            self.fail("Requested application was not selected")

    def test_selected_application_does_not_expand_unrelated_settings(self) -> None:
        with self.manifest.open("a") as stream:
            stream.write("""  - name: Other
    slug: other
    launch_url: "${UNRELATED_URL}"
    group: users
    provider:
      type: oidc
      name: Other
      client_id: "${UNRELATED_ID}"
""")
        loaded = authentik_apps.load_manifest(self.manifest, self.env, self.host, "grafana")
        if [app["slug"] for app in loaded["applications"]] != ["grafana"]:
            self.fail("Selected application did not exclude unrelated settings")

    def test_rejects_undeclared_selected_application(self) -> None:
        loaded = authentik_apps.load_manifest(self.manifest, self.env, self.host)
        try:
            authentik_apps.select_application(loaded, "immich")
        except authentik_apps.ConfigError:
            return
        self.fail("Undeclared application selection was accepted")

    def test_validates_all_client_secrets_before_mutation(self) -> None:
        manifest = authentik_apps.load_manifest(self.manifest, self.env, self.host)
        with patch.object(authentik_apps, "ensure_group", side_effect=self.fail):
            try:
                authentik_apps.apply(manifest, object(), self.host / "routes.yml", self.host / "apply.lock")
            except authentik_apps.ConfigError:
                return
        self.fail("Missing OIDC client secret did not stop mutations")

    def test_labctl_client_secret_used_for_provider(self) -> None:
        if authentik_apps.oidc_client_secret({"labctl_client_secret": "synthetic"}) != "synthetic":
            self.fail("resolved secret not used")

    def test_labctl_client_secret_variable_must_be_selected(self) -> None:
        app = {"provider": {"client_secret_variable": "UNREQUESTED"}}
        with self.assertRaises(authentik_apps.ConfigError):  # noqa: PT027
            authentik_apps.bind_labctl_client_secret(app, {"UNREQUESTED": "synthetic"}, ["OTHER"])

    def test_client_secret_source_must_be_unambiguous(self) -> None:
        self.manifest.write_text(
            self.manifest.read_text().replace(
                "client_secret_file: grafana/secret", "client_secret_file: grafana/secret\n      client_secret_variable: SECRET"
            )
        )
        with self.assertRaises(authentik_apps.ConfigError):  # noqa: PT027
            authentik_apps.load_manifest(self.manifest, self.env, self.host)

    def test_single_app_rejects_mismatched_domains_before_api(self) -> None:
        args = SimpleNamespace(host="host", manifest=self.manifest, application="gitea", labctl_resolved=False, apply=True)

        def resolve(_config, stack, names):
            values = dict.fromkeys(names, "synthetic-secret")
            values["MYDOMAIN"] = "auth.example" if stack == "core/authentik" else "app.example"
            return values

        with (
            patch.object(authentik_apps, "ROOT", self.host),
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            patch.object(authentik_apps, "AuthentikClient") as client,
            self.assertRaisesRegex(authentik_apps.ConfigError, "domain differs") as error,  # noqa: PT027
        ):
            authentik_apps.run(args)
        client.assert_not_called()
        if "synthetic-secret" in str(error.exception):
            self.fail("secret leaked in error")

    def test_single_app_uses_selected_settings(self) -> None:
        token = self.host / "config/profiles/host/authentik/api-token"
        token.parent.mkdir(parents=True)
        token.write_text("synthetic-token")
        (self.host / "config/profiles/host/services.yaml").write_text("backend: compose\n")
        self.manifest.write_text(
            self.manifest.read_text()
            .replace("slug: grafana", "slug: gitea")
            .replace("${CLIENT_ID}", "${GITEA_AUTHENTIK_CLIENT_ID}")
            .replace("client_secret_file: grafana/secret", "client_secret_variable: GITEA_AUTHENTIK_CLIENT_SECRET")
        )
        args = SimpleNamespace(
            host="host", manifest=self.manifest, application="gitea", labctl_resolved=False, outpost_routes=self.host / "routes", apply=False
        )
        requested = []

        def resolve(_config, stack, names):
            requested.append(stack)
            values = dict(self.env, GITEA_AUTHENTIK_CLIENT_SECRET="synthetic-secret")  # noqa: S106
            return {name: values.get(name, "synthetic") for name in names}

        def verify_plan(manifest, _client, _routes):
            if authentik_apps.oidc_client_secret(manifest["applications"][0]["provider"]) != "synthetic-secret":
                self.fail("resolved credential was not passed to the provider")
            return []

        with (
            patch.object(authentik_apps, "ROOT", self.host),
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            patch.object(authentik_apps, "load_outpost_routes", return_value={}),
            patch.object(authentik_apps, "plan", side_effect=verify_plan),
        ):
            if authentik_apps.run(args) != 0:
                self.fail("selected onboarding failed")
        if requested != ["core/authentik", "dev/gitea"]:
            self.fail("selected onboarding did not resolve both stacks")

    def test_batch_rejects_domain_mismatch_with_authentik(self) -> None:
        config = self.host / "services.yaml"
        config.write_text("services: []\n")

        def resolve(_config, stack, names):
            return dict.fromkeys(names, "auth.example" if stack == "core/authentik" else "app.example")

        with (
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            self.assertRaisesRegex(authentik_apps.ConfigError, "domain differs"),  # noqa: PT027
        ):
            authentik_apps.load_labctl_batch(config, self.manifest, self.host)

    def test_forwardauth_stack_domain_checked_before_api(self) -> None:
        self.manifest.write_text(self.manifest.read_text().replace("slug: grafana", "slug: obsidian"))
        config = self.host / "services.yaml"
        config.write_text("services: []\n")
        requested = []

        def resolve(_config, stack, names):
            requested.append(stack)
            return dict.fromkeys(names, "auth.example" if stack == "core/authentik" else "vault.example")

        args = SimpleNamespace(host="host", manifest=self.manifest, application="obsidian", labctl_resolved=False, apply=True)
        with (
            patch.object(authentik_apps, "ROOT", self.host),
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            patch.object(authentik_apps, "AuthentikClient") as client,
        ):
            with self.assertRaisesRegex(authentik_apps.ConfigError, "domain differs"):
                authentik_apps.run(args)
            with self.assertRaisesRegex(authentik_apps.ConfigError, "domain differs"):
                authentik_apps.load_labctl_batch(config, self.manifest, self.host)
        client.assert_not_called()
        self.assertEqual(requested, ["core/authentik", "tools/obsidian"] * 2)

    def test_forwardauth_matching_domains_use_stack_settings(self) -> None:
        self.manifest.write_text("""version: 1
authentik:
  url: "${AUTHENTIK_URL}"
  token_file: authentik/api-token
  outpost: authentik Embedded Outpost
applications:
  - name: Obsidian
    slug: obsidian
    launch_url: "https://obsidian.${MYDOMAIN}/"
    group: admins
    provider:
      type: proxy_forward_auth
      name: Obsidian
      external_host: "https://obsidian.${MYDOMAIN}/"
      mode: forward_single
      outpost: authentik Embedded Outpost
""")
        host_dir = self.host / "config/profiles/host"
        (host_dir / "authentik").mkdir(parents=True)
        (host_dir / "authentik/api-token").write_text("synthetic-token")
        config = host_dir / "services.yaml"
        config.write_text("services: []\n")
        requested = []

        def resolve(_config, stack, names):
            requested.append(stack)
            values = {"AUTHENTIK_URL": "https://sso.example.test", "MYDOMAIN": "example.test"}
            return {name: values[name] for name in names}

        args = SimpleNamespace(
            host="host", manifest=self.manifest, application="obsidian", labctl_resolved=False, outpost_routes=self.host / "routes", apply=False
        )
        with (
            patch.object(authentik_apps, "ROOT", self.host),
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            patch.object(authentik_apps, "load_outpost_routes", return_value={}),
            patch.object(authentik_apps, "plan", return_value=[]),
        ):
            self.assertEqual(authentik_apps.run(args), 0)
            result = authentik_apps.load_labctl_batch(config, self.manifest, host_dir)
        self.assertEqual(result["applications"][0]["provider"]["external_host"], "https://obsidian.example.test/")
        self.assertEqual(requested, ["core/authentik", "tools/obsidian"] * 2)

    def test_labctl_batch_resolves_every_stack_before_use(self) -> None:
        config = self.host / "services.yaml"
        config.write_text("services: []\n")
        (self.host / "grafana").mkdir()
        (self.host / "grafana/secret").write_text("synthetic")
        requested = []

        def resolve(_config, stack, names):
            requested.append(stack)
            values = {
                "AUTHENTIK_URL": "https://sso.example.test",
                "MYDOMAIN": "example.test",
                "GRAFANA_AUTHENTIK_CLIENT_ID": "grafana",
            }
            return {name: values[name] for name in names}

        self.manifest.write_text(self.manifest.read_text().replace("${CLIENT_ID}", "${GRAFANA_AUTHENTIK_CLIENT_ID}"))
        with patch.object(authentik_apps, "labctl_values", side_effect=resolve):
            result = authentik_apps.load_labctl_batch(config, self.manifest, self.host)
        if requested != ["core/authentik", "monitoring/grafana"] or result["applications"][0]["slug"] != "grafana":
            self.fail("batch did not resolve shared and application stack settings")

    def test_labctl_batch_fails_on_concurrent_manifest_change(self) -> None:
        config = self.host / "services.yaml"
        config.write_text("services: []\n")

        def resolve(_config, _stack, names):
            config.write_text("services: [changed]\n")
            values = {"AUTHENTIK_URL": "https://sso.example.test", "MYDOMAIN": "example.test", "GRAFANA_AUTHENTIK_CLIENT_ID": "grafana"}
            return {name: values[name] for name in names}

        self.manifest.write_text(self.manifest.read_text().replace("${CLIENT_ID}", "${GRAFANA_AUTHENTIK_CLIENT_ID}"))
        with (
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            self.assertRaisesRegex(authentik_apps.ConfigError, "changed during batch"),  # noqa: PT027
        ):
            authentik_apps.load_labctl_batch(config, self.manifest, self.host)

    def test_labctl_batch_requires_all_client_secrets_before_return(self) -> None:
        config = self.host / "services.yaml"
        config.write_text("services: []\n")
        self.manifest.write_text(self.manifest.read_text().replace("${CLIENT_ID}", "${GRAFANA_AUTHENTIK_CLIENT_ID}"))

        def resolve(_config, _stack, names):
            values = {"AUTHENTIK_URL": "https://sso.example.test", "MYDOMAIN": "example.test", "GRAFANA_AUTHENTIK_CLIENT_ID": "grafana"}
            return {name: values[name] for name in names}

        with (
            patch.object(authentik_apps, "labctl_values", side_effect=resolve),
            self.assertRaisesRegex(authentik_apps.ConfigError, "client secret file"),  # noqa: PT027
        ):
            authentik_apps.load_labctl_batch(config, self.manifest, self.host)

    def test_adds_missing_outpost_route(self) -> None:
        routes = self.host / "authentik-outposts.yml"
        routes.write_text("http:\n  routers:\n    existing: {}\n  services:\n    authentik-outpost: {}\n")
        os.chmod(routes, 0o640)
        app = {"slug": "adminer", "provider": {"external_host": "https://adminer.example.test/"}}
        if not authentik_apps.add_outpost_route(routes, app, "example.test"):
            self.fail("Missing callback route was not added")
        if authentik_apps.add_outpost_route(routes, app, "example.test"):
            self.fail("Existing callback route was added again")
        content = routes.read_text()
        if 'Host(`adminer.{{env "MYDOMAIN"}}`)' not in content:
            self.fail("Callback host did not preserve the domain template")
        if routes.stat().st_mode & 0o777 != 0o640:
            self.fail("Callback route replacement did not preserve file permissions")


if __name__ == "__main__":
    unittest.main()
