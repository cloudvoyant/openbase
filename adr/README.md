# Architecture Decision Records

Records use a [MADR](https://adr.github.io/madr/)-derived format that compares options before stating the decision; see [template.md](template.md). Each new record lives at `NNNN-kebab-title/ADR.md`, numbered sequentially. Put diagrams and other static resources in the same directory and link to them relative to `ADR.md`. A proposed record describes a decision under discussion, not an implemented contract. Add a linked row below only after authoring a record.

| ADR | Status | Summary |
| --- | --- | --- |
| [0001](0001-kubernetes-primitives-and-gke-cluster/ADR.md) | proposed | High-level stateless Kubernetes primitives (`Cluster`, `public`/`internal`/`private` Knative `Service` with Envoy `SecurityPolicy` & keyless `cert-manager`, `SandboxPool`) and custom-VPC zonal GKE Standard cluster (`gcp.NewGKECluster`) |
| [0002](0002-unified-component-contracts-branchfrom-links-visibility/ADR.md) | proposed | Unified OpenBase contracts: `core.BranchConfig`, `Links` runtime env/secret bindings, 3-tier `core.Visibility`, cross-project `openbase.LookupEnv`, and `neon.Project` naming (`DIFF-344`) |
| [0003](0003-post-k8s-openbase-api-ergonomics/ADR.md) | accepted | Post-Kubernetes OpenBase API ergonomics: `libs/components/openbase` (`NewCluster`/`NewService`/`NewSandboxPool`), per-`ctx` memoized `DefaultPlatform`/`DefaultShared` (`organization/openbase/platform`), Helm add-ons, and auto-brokered cross-provider `Links` (`CLO-303`) |

## References

- [Architecture Decision Records](https://github.com/architecture-decision-record/architecture-decision-record)
- [MADR template](https://github.com/architecture-decision-record/architecture-decision-record/tree/main/locales/en/templates/decision-record-template-of-the-madr-project)
