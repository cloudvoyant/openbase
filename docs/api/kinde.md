---
title: Kinde
order: 5
---

# Kinde API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/kinde"
```

---

## `NewAccount` / `LookupAccount`

```go
func NewAccount(ctx *pulumi.Context, name string, args *AccountArgs, opts ...pulumi.ResourceOption) (*Account, error)
func LookupAccount(plat *core.ScopeRef, name string) *AccountRef
```

Registers Kinde Business account environments (`"non-prod"` and `"prod"`) and discovers shared authentication connections in `infra/platform`.

### `AccountArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug. |
| `Environments` | `map[string]EnvironmentCredentials` | Yes | Map of Kinde environments (typically keyed by `kinde.DefaultNonProdEnvironment` `"non-prod"` and `kinde.DefaultProdEnvironment` `"prod"`). |
| `BaseDomain` | `string` | No | Optional default base domain propagated to downstream `kinde.Project`s. |
| `SkipConnectionLookup` | `bool` | No | Skips automatic `email:password` connection discovery when `true`. |

### `EnvironmentCredentials`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Domain` | `string` | Yes | Kinde environment hostname (with or without `https://`). |
| `ClientID` | `pulumi.StringInput` | Yes | Kinde Management API M2M application client ID. |
| `ClientSecret` | `pulumi.StringInput` | Yes | Kinde Management API M2M application client secret. |
| `Audience` | `string` | No | Overrides default `<issuer>/api` Management API token audience. |

Outputs: `NonProdIssuerURL`, `ProdIssuerURL`, `BaseDomain`, `EmailPasswordConn`.

---

## `NewProject` / `LookupProject`

```go
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error)
func LookupProject(shared *core.ScopeRef, name string) *ProjectRef
```

Provisions paired `NonProd` (localhost + `dev` + `preview-*` wildcards) and `Prod` (`stage` + `prod`) Kinde OIDC Applications in `infra/shared`.

### `ProjectArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)`. |
| `NonProd` / `Prod` | `EnvironmentCredentials` | No | Explicit credential overrides when `Account` is omitted. |
| `NonProdEnvironment` / `ProdEnvironment` | `string` | No | Custom environment keys inside `Account.Environments` (default `"non-prod"` / `"prod"`). |
| `AppName` | `string` | No | Display name for the registered Kinde OIDC applications. |
| `BaseDomain` | `string` | No | Base domain used to derive environment callback URLs. |
| `DevDomain` / `StageDomain` / `ProdDomain` | `string` | No | Explicit primary domain per environment. |
| `ExtraDevDomains` / `ExtraStageDomains` / `ExtraProdDomains` | `[]string` | No | Additional allowed domains per environment. |
| `VercelProjectName` / `VercelTeamSlug` | `string` | No | Used to derive Vercel preview wildcard redirect URIs. |
| `CallbackPath` | `string` | No | OAuth callback path (defaults to `"/api/auth/kinde_callback"`). |
| `ExtraNonProdRedirectURIs` / `ExtraNonProdLogoutURIs` | `[]string` | No | Extra redirect/logout URIs registered on the NonProd app. |
| `ExtraProdRedirectURIs` / `ExtraProdLogoutURIs` | `[]string` | No | Extra redirect/logout URIs registered on the Prod app. |
| `ImportNonProdAppID` / `ImportProdAppID` | `string` | No | Existing Kinde Application IDs to import. |
| `RetainApplicationsOnDelete` | `bool` | No | Retains Kinde applications on stack destroy when `true`. |
| `SkipEmailPasswordConn` | `bool` | No | Skips attaching the `email:password` connection on the NonProd app. |

Outputs: `NonProdIssuerURL`, `NonProdAppID`, `NonProdClientID`, `NonProdClientSecret`, `ProdIssuerURL`, `ProdAppID`, `ProdClientID`, `ProdClientSecret`, `EmailPasswordConn`.

---

## `NewOidcApp`

```go
func NewOidcApp(ctx *pulumi.Context, name string, args *OidcAppArgs, opts ...pulumi.ResourceOption) (*OidcApp, error)
```

Routes `dev` / `preview-*` stacks to `NonProd` credentials and `stage` / `prod` stacks to `Prod` credentials without creating duplicate Kinde applications per branch.

### `OidcAppArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)`. |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `SiteURL` | `pulumi.StringInput` | No | Explicit application base URL (used to compute `RedirectURL`, `PostLoginRedirectURL`, and `PostLogoutRedirectURL`). |
| `IssuerURL` / `ClientID` / `ClientSecret` | `pulumi.StringInput` | No | Explicit OIDC credential overrides when `Project` is omitted. |
| `BaseDomain` / `DevDomain` / `StageDomain` / `ProdDomain` | `string` | No | Domain overrides used when `SiteURL` is omitted. |
| `CallbackPath` / `PostLoginPath` / `PostLogoutPath` | `string` | No | OAuth callback and redirect paths. |

### `OidcApp` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `KindeEnvironment` | `string` | Resolved tier (`"non-prod"` or `"prod"`). |
| `IssuerURL` | `pulumi.StringOutput` | Kinde OIDC issuer URL. |
| `ClientID` | `pulumi.StringOutput` | Kinde OIDC client ID. |
| `ClientSecret` | `pulumi.StringOutput` | Secret-wrapped Kinde OIDC client secret. |
| `SiteURL` | `pulumi.StringOutput` | Resolved application base URL. |
| `RedirectURL` | `pulumi.StringOutput` | Full OAuth callback URL. |
| `PostLoginRedirectURL` | `pulumi.StringOutput` | Full post-login redirect URL. |
| `PostLogoutRedirectURL` | `pulumi.StringOutput` | Full post-logout redirect URL. |
