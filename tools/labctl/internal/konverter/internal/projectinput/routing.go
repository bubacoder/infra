package projectinput

// DisableTraefikLabel explicitly removes Docker routing labels from the
// Kubernetes projection. It is used for host-networked applications whose
// access path must be configured separately.
const DisableTraefikLabel = "konverter.disable-traefik"

// DisableHomepageDiscoveryLabel removes Homepage discovery labels from the
// Kubernetes projection while leaving Docker discovery unchanged.
const DisableHomepageDiscoveryLabel = "konverter.disable-homepage-discovery"
