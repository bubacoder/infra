# Homepage discovery

These are explicit converter integrations, not application deployment tests.
Enable `homepageDiscovery: true` in version-1 converter config. Otherwise
Homepage labels remain diagnosed omissions. Translation does not grant API or
network access, create routes, or prove rendered functionality.

## Route discovery

```yaml
labels:
  homepage.group: Tools
  homepage.name: Worker
  homepage.href: https://worker.example.invalid/
  homepage.icon: worker.png
```

Display fields name/group/description/icon/href/weight/instance map to
`gethomepage.dev/*` annotations on exactly one matching IngressRoute, plus
enabled and the exact generated Pod selector. Name/group are required.
`homepage.show: "false"` suppresses discovery.

Href must be HTTP(S) with a DNS hostname, without credentials/query strings.
Icons may be local paths/names or similarly restricted HTTP(S) URLs. Runtime
templates, control characters, unknown/duplicate case-folded fields and
out-of-range weights fail. Metadata is bounded plaintext, not secret-scanned.
Treat label authors as trusted configuration authors.

The href hostname must match exactly one route. Its rule may be a positive
literal `Host(...)` expression or several such expressions joined by `||`.
Multiple Host arguments are supported; compound/regex/negated rules,
no match or ambiguous matching routers fail rather than guess route semantics.
Services without labels remain unchanged.

All widget fields are omitted with diagnostics, not just credential fields:
blindly copying widgets can leak values or enable backend requests. Docker
server/container references are also omitted. Neither appears in published
discovery metadata. Configure widgets separately through reviewed config.
Homepage cluster mode, Traefik discovery and API access are independent
operator choices.

Workloads without generated routes are not included in Kubernetes Homepage
discovery. Their Homepage labels remain Docker inputs and conversion reports
that route-based discovery cannot preserve the card.
