# IngressRoute regression schema

`ingressroute-v3.6.0.json` is the `traefik.io/v1alpha1` IngressRoute
`openAPIV3Schema` extracted from the [Traefik v3.6.0 CRDs][source].

[source]: https://raw.githubusercontent.com/traefik/traefik/v3.6.0/integration/fixtures/k8s/01-traefik-crd.yml

Source file SHA-256:
`132c57f044e82fdb157f9c83d25c798dabb75a76b63ea9f77b34902a642f87f8`.
Only `description` keys were removed; keys were sorted and JSON compacted.
The Go test additionally forbids unknown fields on objects with declared
properties, to catch fields that Kubernetes would otherwise prune. Metadata is
left to Kubernetes validation. JSON Schema does not validate Traefik expression
syntax, entrypoint/certificate-resolver existence, middleware availability,
network reachability, or live admission. Tests require no network access.

Licensed under the adjacent upstream MIT license.
