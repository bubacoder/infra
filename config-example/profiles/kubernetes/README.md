# Kubernetes profile examples

`offline.yaml` is the self-contained, public conversion fixture. It uses
synthetic identities and `liveChecks: false`; run it from the repository root:

```sh
scripts/labctl config plan \
  --config config-example/profiles/kubernetes/offline.yaml --convert
```

`services.yaml` is a **catalog/checklist**, not a renderable profile. It shows
how a private host profile can reference per-stack converter files and secret
references, but many of those inputs (`converter/common.yaml` and per-stack
files) are intentionally private or host-specific. Do not treat its `up`
entries as a working example or copy it without supplying equivalent reviewed
inputs. Use `offline.yaml` for public CI and reproducible conversion checks.

Only the converter files referenced by `offline.yaml` are required to be
self-contained. Other files under `converter/` are small examples for their
respective stacks and do not make `services.yaml` complete.
