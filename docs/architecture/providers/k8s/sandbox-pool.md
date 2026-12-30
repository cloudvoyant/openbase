---
title: Sandbox Pool
order: 3
---

# k8s.SandboxPool - software architecture

## Overview

`k8s.NewSandboxPool` implements `core.StatelessResource` (`openbase:k8s:SandboxPool`, manifest kind `"k8s-sandbox-pool"`). It provisions a dedicated, defense-in-depth execution namespace for untrusted coding-agent sandboxes managed by `kubernetes-sigs/agent-sandbox` (`Apache-2.0`).

## Isolation layers

```mermaid
flowchart TD
  Pool["k8s.NewSandboxPool"] --> NS["Isolated Namespace\n<project>-<env>-<name>"]
  NS --> Quota["ResourceQuota: sandbox-quota\n(pods <= MaxSandboxes)"]
  NS --> LR["LimitRange: sandbox-defaults\n(CPU/Mem requests & limits)"]
  NS --> RBAC["SA: sandbox-runner\nautomountServiceAccountToken: false\nRead-only namespace events only"]
  NS --> NP["NetworkPolicy: sandbox-isolation\nDeny all Ingress\nEgress: kube-dns + public internet\nBlock 169.254.0.0/16 & RFC1918"]
  NS --> TMPL["SandboxTemplate (extensions.agents.x-k8s.io/v1beta1)\nnetworkPolicyManagement: Unmanaged\nruntimeClassName: gvisor | kata\nopenbase.io/idle-ttl-secs"]
```

- **Namespace isolation:** Sandboxes never share the application workload namespace; each pool creates its own `<project>-<env>-<name>` namespace stamped with canonical OpenBase labels for cost allocation.
- **Runtime isolation:** `RuntimeClassName` (`"gvisor"` or `"kata"`) plus `NodeSelector` and `Tolerations` isolate untrusted workloads onto dedicated kernel-hardened node pools (such as GKE Spot gVisor pools).
- **Network isolation:** `SandboxTemplate` sets `spec.networkPolicyManagement: "Unmanaged"` so OpenBase's explicit `networking.k8s.io/v1` `NetworkPolicy` denies all ingress, permits DNS only to `kube-system/kube-dns`, and blocks cloud metadata (`169.254.169.254` via `169.254.0.0/16`) and internal cluster namespaces (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`).
- **RBAC and quota caps:** `sandbox-runner` disables service-account token auto-mounting and has zero permissions on `secrets` or other namespaces; `ResourceQuota` rejects any pod exceeding `MaxSandboxes`.
- **Service integration:** Passing `*k8s.SandboxPool` in `k8s.ServiceArgs.Links` binds `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, and `SANDBOX_MAX_COUNT`.
