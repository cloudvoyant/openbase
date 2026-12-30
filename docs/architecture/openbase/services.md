---
title: Services, Gateway Auth, and Proxying
order: 2
---

# Services, Gateway Auth, and Proxying

`libs/openbase/services.go` and `libs/openbase/k8s.go` translate `openbaseManifest` service metadata into authenticated HTTP probes, local bypass-injecting reverse proxies, and `kubectl port-forward` tunnels.

```mermaid
flowchart TD
  Start["Backend.DoServiceRequest / NewServiceReverseProxy"] --> Vis{"Service Visibility"}
  Vis -->|"private"| Priv{"Request or Proxy?"}
  Priv -->|"DoServiceRequest"| Err["ErrPrivateServiceNoExternalURL"]
  Priv -->|"PortForwardPrivateService"| PF["Resolve kubeconfig (flag -> KUBECONFIG -> platform manifest)\nkubectl port-forward svc/<svc> <port>:<targetPort>"]
  Vis -->|"public / authenticated / internal"| Auth{"Unauth?"}
  Auth -->|"yes"| NoAuth["Omit auth headers + disable redirects\nExpose 302/401 Gateway auth blocks"]
  Auth -->|"no"| Resolve["ResolveServiceAuth\n1. --jwt / OPENBASE_JWT_TOKEN\n2. OPENBASE_PROTECTION_BYPASS\n3. Stack output protectionBypassSecret\n4. Platform k8s-cluster manifest"]
  Resolve --> Send["Execute via Backend.BuildHTTPClient\n(preserves Host header + optional GatewayAddr dial override)"]
```

## Gateway auth status mapping

| `Visibility` | Environment | `GatewayAuth` label |
| --- | --- | --- |
| `public` | `dev`, `stage`, `prod` | `none` |
| `public` | `preview-*` (default protection) | `preview-protected` |
| `authenticated` | any | `gateway-auth` |
| `internal` | any | `internal-protected` |
| `private` | any | `cluster-only` |
